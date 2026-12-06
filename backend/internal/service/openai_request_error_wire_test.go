//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRequestErrorContractSmartWSWire(t *testing.T) {
	var exported []map[string]any
	for _, stream := range []bool{false, true} {
		for _, passthrough := range []bool{false, true} {
			for _, message := range []string{
				"input_image image_url unsupported image format: unknown",
				"Error while downloading file. Upstream status code: 404.",
				"The image you provided requires 35721 patches after processing, exceeding the limit of 30000. Please resize the image and try again.",
				"Your input exceeds the context window of this model. Please adjust your input and try again.",
			} {
				t.Run(fmt.Sprintf("stream=%v/passthrough=%v/%s", stream, passthrough, message), func(t *testing.T) {
					var calls atomic.Int32
					payload := requestErrorFixture(t, "response.failed", map[string]any{"code": "", "message": message})
					svc, a, httpCalls := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
						conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
						if err != nil {
							return
						}
						defer conn.Close()
						if _, _, err = conn.ReadMessage(); err != nil {
							return
						}
						calls.Add(1)
						if stream {
							_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_error_contract","status":"in_progress"}}`))
							_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","response_id":"resp_error_contract","output_index":0,"content_index":0,"delta":"partial"}`))
						}
						_ = conn.WriteMessage(websocket.TextMessage, payload)
						_, _, _ = conn.ReadMessage()
					})
					a.Type = AccountTypeOAuth
					a.Credentials = map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"}
					a.Extra["openai_passthrough"] = passthrough
					c, rec := forcedWSContext(t, "/v1/responses", 1, "request-error-contract")
					result, err := svc.Forward(c.Request.Context(), c, a, []byte(fmt.Sprintf(`{"model":"gpt-5.1","input":"hello","stream":%v}`, stream)))
					require.Error(t, err)
					require.True(t, isOpenAIRequestFailure(err))
					require.EqualValues(t, 1, calls.Load())
					require.Zero(t, httpCalls.callCount)
					require.NotNil(t, result)
					require.Equal(t, 17, result.Usage.InputTokens)
					require.Equal(t, 3, result.Usage.OutputTokens)
					require.Contains(t, rec.Body.String(), "invalid_request_error")
					require.Contains(t, rec.Body.String(), `"status_code":400`)
					if rec.Code != 400 {
						require.Equal(t, 200, rec.Code)
						require.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")
					}
					exported = append(exported, map[string]any{"status": rec.Code, "content_type": rec.Header().Get("Content-Type"), "body": rec.Body.String()})
				})
			}
		}
	}
	if path := os.Getenv("KING_REQUEST_ERROR_WIRE_EXPORT"); path != "" && !t.Failed() {
		body, err := json.Marshal(exported)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, body, 0600))
	}
}

func TestRequestErrorContractKingTerminalEnvelope(t *testing.T) {
	payload := requestErrorFixture(t, "error", map[string]any{"type": "invalid_request_error", "code": "invalid_value", "message": "bad input", "param": "input"})
	frame := buildOpenAIResponseFailedPayload("resp_1", "gpt-5.1", 1, payload, "")
	require.EqualValues(t, 400, gjson.GetBytes(frame, "response.error.status_code").Int())
	require.Equal(t, "invalid_request_error", gjson.GetBytes(frame, "response.error.type").String())
	failure := smartWSStopFailure(400, payload, nil)
	require.False(t, failure.ShouldRetryNextAccount())
	require.False(t, failure.ShouldReportAccountScheduleFailure())
}

func TestRequestErrorContractNativeWS(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			payload := requestErrorFixture(t, "response.failed", map[string]any{"message": "Error while downloading file. Upstream status code: 404."})
			svc, account, _ := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				calls.Add(1)
				_ = conn.WriteMessage(websocket.TextMessage, payload)
				_, _, _ = conn.ReadMessage()
			})
			localURL := "ws" + strings.TrimPrefix(account.GetOpenAIBaseURL(), "http") + "/v1/responses"
			svc.openaiWSPassthroughDialer = forcedWSTestDialer{url: localURL, delegate: newDefaultOpenAIWSClientDialer()}
			account.Type = AccountTypeOAuth
			account.Credentials["access_token"] = "test-token"
			account.Extra["openai_oauth_responses_websockets_v2_mode"] = mode
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			turnErrors := make(chan error, 2)
			server, finished := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(*gin.Context) *OpenAIWSIngressHooks {
				return &OpenAIWSIngressHooks{AfterTurn: func(_ int, _ *OpenAIForwardResult, err error) { turnErrors <- err }}
			})
			defer server.Close()
			client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			require.NoError(t, err)
			defer client.CloseNow()
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"hello"}`)))
			_, frame, err := client.Read(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 400, gjson.GetBytes(frame, "response.error.status_code").Int())
			require.EqualValues(t, 17, gjson.GetBytes(frame, "response.usage.input_tokens").Int())
			select {
			case turnErr := <-turnErrors:
				require.True(t, isOpenAIRequestFailure(turnErr), "err=%v", turnErr)
			case <-ctx.Done():
				t.Fatal("missing turn result")
			}
			require.EqualValues(t, 1, calls.Load())
			_ = client.CloseNow()
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal("native relay did not stop")
			}
		})
	}
}

func TestRequestErrorContractNativeTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	upstream := newStagedPassthroughConn()
	svc := newPassthroughLifecycleService(passthroughLifecycleConfig(), upstream)
	turnErrors := make(chan error, 3)
	server, finished := startPassthroughLifecycleServerWithHooks(t, ctx, svc, passthroughLifecycleAccount(), func(*gin.Context) *OpenAIWSIngressHooks {
		return &OpenAIWSIngressHooks{AfterTurn: func(_ int, _ *OpenAIForwardResult, err error) { turnErrors <- err }}
	})
	defer server.Close()
	client := dialPassthroughLifecycleClient(t, server)
	defer client.CloseNow()
	for i, fields := range []map[string]any{
		{"type": "invalid_request_error", "message": "bad image"},
		{"type": "server_error", "status_code": 503, "message": "upstream unavailable"},
	} {
		if i > 0 {
			require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.1","input":"next"}`)))
		}
		requirePassthroughUpstreamWrite(t, upstream, time.Second)
		upstream.Send(string(requestErrorFixture(t, "response.failed", fields)))
		_, err := readPassthroughLifecycleFrame(t, client, time.Second)
		require.NoError(t, err)
		select {
		case turnErr := <-turnErrors:
			require.Equal(t, i == 0, isOpenAIRequestFailure(turnErr))
		case <-ctx.Done():
			t.Fatal("missing turn result")
		}
	}
	_ = client.CloseNow()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("native relay did not stop")
	}
}
