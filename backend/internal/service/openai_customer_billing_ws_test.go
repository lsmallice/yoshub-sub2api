package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type customerBillingWSConn struct{ *stagedPassthroughConn }

func (c *customerBillingWSConn) WriteJSON(ctx context.Context, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.WriteFrame(ctx, coderws.MessageText, body)
}

// Exercise real ingress sessions through both transports, then the billing
// pipeline. Omitted tiers must reset between turns despite account acceleration.
func TestOpenAICustomerBillingWebSocketTurns(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		for _, filter := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/filter=%t", mode, filter), func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				upstream := newStagedPassthroughConn()
				cfg := passthroughLifecycleConfig()
				cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
				cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
				cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
				svc := newPassthroughLifecycleService(cfg, upstream)
				account := passthroughLifecycleAccount()
				account.Extra["openai_apikey_responses_websockets_v2_mode"] = mode
				account.Extra[OpenAIForceFastExtraKey] = true
				if mode == OpenAIWSIngressModeCtxPool {
					svc.openaiWSPool = newOpenAIWSConnPool(cfg)
					svc.openaiWSPool.setClientDialerForTest(&stagedPassthroughDialer{conn: &customerBillingWSConn{upstream}})
					defer svc.openaiWSPool.Close()
				}
				repo := &openAIRecordUsageLogRepoStub{inserted: true}
				users := &openAIRecordUsageUserRepoStub{}
				billing := newOpenAIRecordUsageServiceForTest(repo, users, &openAIRecordUsageSubRepoStub{}, nil)
				key := openAIRecordUsageAPIKeyWithGroup(billing, 94, true)
				key.GroupID = i64p(94)
				key.Group.Platform, key.Group.Hydrated, key.Group.Status = PlatformOpenAI, true, StatusActive
				key.Group.FilterOpenAIServiceTier, key.Group.RateMultiplier = filter, 0.14
				ctx = context.WithValue(ctx, ctxkey.Group, key.Group)
				results := make(chan *OpenAIForwardResult, 3)
				hooks := &OpenAIWSIngressHooks{AfterTurn: func(_ int, result *OpenAIForwardResult, err error) {
					if result != nil && err == nil {
						results <- result
					}
				}}
				server, done := startPassthroughHookRecordingServer(t, ctx, svc, account, hooks)
				defer server.Close()
				client := dialPassthroughLifecycleClientWithPayload(t, server, `{"type":"response.create","model":"gpt-6.2-sol","service_tier":"fast"}`)
				defer client.CloseNow()
				for turn, requested := range []string{"priority", "", "flex"} {
					if turn > 0 {
						body := map[string]any{"type": "response.create", "model": "gpt-6.2-sol"}
						if requested != "" {
							body["service_tier"] = requested
						}
						data, err := json.Marshal(body)
						require.NoError(t, err)
						writeCtx, stop := context.WithTimeout(ctx, 3*time.Second)
						err = client.Write(writeCtx, coderws.MessageText, data)
						stop()
						require.NoError(t, err)
					}
					out := requirePassthroughUpstreamWrite(t, upstream, 3*time.Second)
					require.Equal(t, "priority", gjson.GetBytes(out, "service_tier").String())
					upstream.Send(fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_bill_%d","model":"gpt-6.2-sol","service_tier":"priority","usage":{"input_tokens":100,"output_tokens":10}}}`, turn))
					_, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
					require.NoError(t, err)
					var result *OpenAIForwardResult
					select {
					case result = <-results:
					case <-time.After(3 * time.Second):
						t.Fatal("missing turn result")
					}
					require.NotNil(t, result.RequestedServiceTier)
					require.Equal(t, requested, *result.RequestedServiceTier)
					require.NoError(t, billing.RecordUsage(ctx, &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 2}, Account: account}))
					factor := 1.0
					if !filter && turn == 0 {
						factor = 2
					}
					if !filter && turn == 2 {
						factor = 0.5
					}
					require.InDelta(t, 0.0003*factor, repo.lastLog.TotalCost, 1e-12)
					require.InDelta(t, 0.0003*factor*0.14, users.lastAmount, 1e-12)
					require.Equal(t, "priority", *repo.lastLog.UpstreamServiceTier)
				}
				client.CloseNow()
				cancel()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("session did not exit")
				}
			})
		}
	}
}
