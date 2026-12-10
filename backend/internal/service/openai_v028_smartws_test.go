//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type v028SmartWSHTTPRecorder struct {
	codexCompressionCaptureUpstream
	calls             int
	replayable        bool
	redirectsDisabled bool
}

func (u *v028SmartWSHTTPRecorder) Do(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
	u.calls++
	u.replayable = req.GetBody != nil
	u.redirectsDisabled = HTTPUpstreamRedirectsDisabled(req.Context())
	resp, err := u.codexCompressionCaptureUpstream.Do(req, proxy, accountID, concurrency)
	if err == nil {
		resp.Header.Set("Content-Type", "application/json")
		resp.Body = io.NopCloser(strings.NewReader(`{"id":"resp_http","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":1}}`))
	}
	return resp, err
}

// Exercise the actual plugin/transport boundary, not only the zstd helper:
// eligible WS frames must remain JSON; HTTP fallback can compress only once
// the final transport is known and must still forbid implicit HTTP replay.
func TestV028SmartWSCompressionAndAnnouncedLimit(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "compression_off", true: "compression_on"}[enabled], func(t *testing.T) {
			var dials, dispatched atomic.Int32
			frames := make(chan []byte, 2)
			s, account, _ := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := forcedWSUpgrader.Upgrade(w, r, http.Header{http.CanonicalHeaderKey(openAIWSMaxMessageBytesHeader): {"2048"}})
				if err != nil {
					return
				}
				defer conn.Close()
				dials.Add(1)
				for {
					_, frame, err := conn.ReadMessage()
					if err != nil {
						return
					}
					dispatched.Add(1)
					frames <- frame
					if err := conn.WriteMessage(websocket.TextMessage, []byte(forcedWSCompleted)); err != nil {
						return
					}
				}
			})
			account.Type = AccountTypeOAuth
			account.Credentials = map[string]any{"access_token": "test-token"}
			account.Extra["openai_oauth_responses_websockets_v2_mode"] = OpenAIWSIngressModeCtxPool
			account.Extra["codex_request_compression"] = enabled
			t.Cleanup(func() { recordOpenAIWSUpstreamMessageLimit(account.ID, nil) })
			u := &v028SmartWSHTTPRecorder{}
			s.httpUpstream = u
			invoke := func(body []byte) ([]byte, bool) {
				t.Helper()
				c, _ := forcedWSContext(t, "/v1/responses", 501, "v028")
				req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, chatgptCodexURL, bytes.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer test-token")
				req.Header.Set("Content-Type", "application/json")
				resp, err := s.doOpenAIUpstream(req, "", account, c)
				require.NoError(t, err)
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				return data, isOpenAIHTTPWSResponse(resp)
			}
			large := []byte(`{"model":"gpt-5.1","stream":true,"input":[{"role":"user","content":"` + strings.Repeat("long context ", 400) + `"}],"metadata":{"exact":9007199254740993}}`)
			// The first handshake already announces the smaller limit. No create
			// frame may be sent before the gateway learns this limit.
			_, ws := invoke(large)
			require.False(t, ws)
			require.Equal(t, 1, u.calls)
			require.Zero(t, dispatched.Load())
			require.False(t, u.replayable)
			require.True(t, u.redirectsDisabled)
			if enabled {
				require.Equal(t, "zstd", u.header.Get("Content-Encoding"))
				require.Equal(t, large, decodeZstd(t, u.body))
			} else {
				require.Empty(t, u.header.Get("Content-Encoding"))
				require.Equal(t, large, u.body)
			}
			// The un-dispatched socket stays healthy and can serve a smaller
			// request. Compression must not affect its response.create JSON.
			small := []byte(`{"model":"gpt-5.1","stream":true,"input":[{"type":"reasoning","encrypted_content":"opaque-valid","summary":[]},{"role":"user","content":"hello"}],"metadata":{"exact":9007199254740993}}`)
			data, ws := invoke(small)
			require.True(t, ws)
			require.Contains(t, string(data), "response.completed")
			frame := <-frames
			require.True(t, json.Valid(frame))
			require.JSONEq(t, gjson.GetBytes(small, "input").Raw, gjson.GetBytes(frame, "input").Raw)
			require.Equal(t, "9007199254740993", gjson.GetBytes(frame, "metadata.exact").Raw)
			require.EqualValues(t, 1, dials.Load())
			require.EqualValues(t, 1, dispatched.Load())
			// A later lease must enforce its own socket's announced limit too.
			_, ws = invoke(large)
			require.False(t, ws)
			require.Equal(t, 2, u.calls)
			require.EqualValues(t, 1, dials.Load())
			require.EqualValues(t, 1, dispatched.Load())
		})
	}
}

func TestV028CapacityShedLongWaitDoesNotReenableSameAccountRetry(t *testing.T) {
	s := &OpenAIGatewayService{}
	account := &Account{ID: 901, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	c, _ := forcedWSContext(t, "/v1/responses", 1, "capacity")
	payload := []byte(`{"type":"response.failed","response":{"error":{"type":"server_error","code":"server_is_overloaded","message":"capacity exceeded"}}}`)
	failure := s.newOpenAIStreamFailoverError(c, account, false, "req_v028", payload, "capacity exceeded", http.Header{"Retry-After": {"120"}})
	require.False(t, failure.RetryableOnSameAccount)
	require.True(t, failure.PreserveUpstreamError)
	require.True(t, failure.ShouldRetryNextAccount())
	for _, handshake := range []bool{false, true} {
		for _, seconds := range []int{2, 120} {
			t.Run(fmt.Sprintf("handshake=%v/wait=%d", handshake, seconds), func(t *testing.T) {
				c, _ := forcedWSContext(t, "/v1/responses", 1, "capacity")
				if !handshake {
					beginSmartWSDispatch(c).state.Store(smartWSMayBeSent)
				}
				failure := s.smartWSRetryableRejection(c, account, http.StatusServiceUnavailable,
					http.Header{"Retry-After": {fmt.Sprint(seconds)}}, payload, handshake, "gpt-5.1")
				require.NotNil(t, failure)
				require.Equal(t, seconds == 2, failure.RetryableOnSameAccount)
				require.True(t, failure.PreserveUpstreamError)
			})
		}
	}
}

func TestV028SmartWSReasoningOnlyCompletionDoesNotReplayBillableWork(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("http_fallback=%v", fallback), func(t *testing.T) {
			terminal := `{"type":"response.completed","response":{"id":"resp_reasoning_only","model":"gpt-5.1","status":"completed","output":[{"type":"reasoning","encrypted_content":"opaque","summary":[]}],"usage":{"input_tokens":40,"output_tokens":9,"output_tokens_details":{"reasoning_tokens":9}}}}`
			var generations atomic.Int32
			s, account, transport := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				if fallback {
					w.WriteHeader(http.StatusUpgradeRequired)
					return
				}
				conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				generations.Add(1)
				_ = conn.WriteMessage(websocket.TextMessage, []byte(terminal))
			})
			if fallback {
				transport.responses = []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + terminal + "\n\n"))}}
			}
			c, _ := forcedWSContext(t, "/v1/responses", 51, "reasoning-only")
			result, err := s.Forward(context.Background(), c, account, []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`))
			require.Error(t, err, "a reasoning-only terminal must not be presented as a visible answer")
			require.NotNil(t, result, "observed usage must survive an empty-answer error")
			require.Equal(t, 40, result.Usage.InputTokens)
			require.Equal(t, 9, result.Usage.OutputTokens)
			require.Equal(t, !fallback, result.OpenAIWSMode)
			require.Equal(t, "resp_reasoning_only", result.ResponseID)
			var failure *UpstreamFailoverError
			require.True(t, errors.As(err, &failure), "preserve the empty-answer failure")
			require.False(t, failure.RetryableOnSameAccount)
			require.False(t, failure.ShouldRetryNextAccount())
			require.EqualValues(t, 1, int(generations.Load())+transport.callCount)
		})
	}
}
