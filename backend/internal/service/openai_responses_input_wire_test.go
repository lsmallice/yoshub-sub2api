//go:build unit

package service

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexInputList_NativeWireEveryTurn(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		for _, credential := range []string{AccountTypeOAuth, AccountTypeSetupToken} {
			t.Run(mode+"/"+credential, func(t *testing.T) {
				requests := make(chan []byte, 4)
				svc, account, _ := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
					conn, err := coderws.Accept(w, r, nil)
					if err != nil {
						return
					}
					defer conn.CloseNow()
					for turn := 1; turn <= 4; turn++ {
						_, payload, err := conn.Read(r.Context())
						if err != nil {
							return
						}
						requests <- payload
						completed := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_input_%d","status":"completed","usage":{"input_tokens":3,"output_tokens":1}}}`, turn)
						if err := conn.Write(r.Context(), coderws.MessageText, []byte(completed)); err != nil {
							return
						}
					}
					_, _, _ = conn.Read(r.Context())
				})
				// Both native dial paths must stay on the local fake upstream.
				localURL := "ws" + strings.TrimPrefix(account.GetOpenAIBaseURL(), "http") + "/v1/responses"
				svc.openaiWSPassthroughDialer = forcedWSTestDialer{url: localURL, delegate: newDefaultOpenAIWSClientDialer()}
				account.Type = credential
				account.Credentials["access_token"] = "test-token"
				account.Credentials["chatgpt_account_id"] = "test-account"
				account.Extra["openai_oauth_responses_websockets_v2_mode"] = mode
				frames, _ := nativeContractFramesWithCompletion(t, svc, account, true,
					`{"type":"response.create","model":"gpt-5.1","input":"first","service_tier":"priority"}`,
					`{"type":"response.create","model":"gpt-5.1","input":"second","service_tier":"priority","previous_response_id":"resp_input_1"}`,
					`{"type":"response.create","model":"gpt-5.1","input":null,"service_tier":"priority","previous_response_id":"resp_input_2"}`,
					`{"type":"response.create","model":"gpt-5.1","service_tier":"priority","previous_response_id":"resp_input_3"}`)
				require.Len(t, frames, 4)
				require.Len(t, requests, 4)
				for turn := 0; turn < 4; turn++ {
					payload := <-requests
					require.True(t, gjson.GetBytes(payload, "input").IsArray(), "turn %d: Codex must receive a list", turn+1)
					require.Equal(t, "priority", gjson.GetBytes(payload, "service_tier").String())
					if turn < 2 {
						text := []string{"first", "second"}[turn]
						require.Contains(t, gjson.GetBytes(payload, "input").Raw, text)
					}
				}
			})
		}
	}
}

func TestResponsesInputGuard_ServiceRejectsWithoutDial(t *testing.T) {
	for _, mode := range []string{OpenAIWSIngressModeCtxPool, OpenAIWSIngressModePassthrough} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			svc, account, _ := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			})
			account.Extra["openai_apikey_responses_websockets_v2_mode"] = mode
			frames, err := nativeContractFrames(t, svc, account, `{"type":"response.create","model":"gpt-5.1","input":42}`)
			var inputErr *OpenAIResponsesInputValidationError
			require.ErrorAs(t, err, &inputErr)
			require.Empty(t, frames)
			require.Zero(t, calls.Load())
		})
	}
}

func TestCodexInputList_HTTPToSmartWSWire(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			for _, input := range []string{`"hello"`, `null`} {
				t.Run(fmt.Sprintf("passthrough=%v/stream=%v/input=%s", passthrough, stream, input), func(t *testing.T) {
					requests := make(chan []byte, 1)
					svc, account, upstream := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
						conn, err := coderws.Accept(w, r, nil)
						if err != nil {
							return
						}
						defer conn.CloseNow()
						_, payload, err := conn.Read(r.Context())
						if err != nil {
							return
						}
						requests <- payload
						_ = conn.Write(r.Context(), coderws.MessageText, []byte(forcedWSCompleted))
						_, _, _ = conn.Read(r.Context())
					})
					account.Type = AccountTypeOAuth
					account.Credentials = map[string]any{"access_token": "test-token", "chatgpt_account_id": "test-account"}
					account.Extra["openai_passthrough"] = passthrough
					c, _ := forcedWSContext(t, "/v1/responses", 1, "input-guard")
					body := fmt.Sprintf(`{"model":"gpt-5.1","input":%s,"stream":%v}`, input, stream)
					result, err := svc.Forward(c.Request.Context(), c, account, []byte(body))
					require.NoError(t, err)
					require.NotNil(t, result)
					require.True(t, result.OpenAIWSMode)
					require.Zero(t, upstream.callCount)
					require.Len(t, requests, 1)
					require.True(t, gjson.GetBytes(<-requests, "input").IsArray())
				})
			}
		}
	}
}
