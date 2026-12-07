//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const reasoningRecoveryError = `{"type":"error","status":400,"error":{"type":"invalid_request_error","code":"invalid_encrypted_content","message":"The encrypted content could not be verified. Reason: Encrypted content could not be decrypted or parsed."}}`
const reasoningRecoveryBody = `{"model":"gpt-5.1","stream":true,"input":[{"type":"reasoning","summary":[],"encrypted_content":"broken"},{"role":"user","content":"keep this input"}]}`

func reasoningRecoverySSE(frames ...string) *http.Response {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("event: " + gjson.Get(frame, "type").String() + "\ndata: " + frame + "\n\n")
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body.String()))}
}

// Use the real Forward owner and the actual WS adapter. The fake provider
// records every generation; no live service or credential is involved.
func TestReasoningRecoveryPreservesInputAndSuccessfulAttempt(t *testing.T) {
	const summary = `{"type":"reasoning","id":"rs_summary","summary":[{"type":"summary_text","text":"keep summary"}],"content":null,"encrypted_content":"broken-summary","opaque":9007199254740993}`
	const cleanSummary = `{"type":"reasoning","id":"rs_summary","summary":[{"type":"summary_text","text":"keep summary"}],"opaque":9007199254740993}`
	input := strings.TrimSuffix(encryptedWireInput, "]") + "," + summary + "]"
	created := strings.ReplaceAll(strings.ReplaceAll(forcedWSCreated, "resp_force", "resp_rejected"), `"status":"in_progress"`, `"status":"in_progress","usage":null,"output":[]`)
	// The first item has only opaque reasoning. Every other item, including
	// compaction, Agent ciphertext and paired tool history, must survive.
	want := "[" + strings.SplitN(encryptedWireInput, "},", 2)[1]
	want = strings.TrimSuffix(want, "]") + "," + cleanSummary + "]"
	for _, route := range []string{"ws_first_error", "ws_metadata_error", "ws_failed", "http_error", "http_failed", "http_400", "fallback_400", "fallback_error"} {
		t.Run(route, func(t *testing.T) {
			var calls atomic.Int32
			wire := make(chan []byte, 3)
			auth := make(chan string, 3)
			first := reasoningRecoveryError
			if strings.HasSuffix(route, "failed") {
				first = encryptedWireFailed
			}
			s, a, h := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(route, "fallback") {
					w.WriteHeader(http.StatusUpgradeRequired)
					return
				}
				conn, err := forcedWSUpgrader.Upgrade(w, r, http.Header{"X-Request-Id": {"ws-success"}})
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					_, body, err := conn.ReadMessage()
					if err != nil {
						return
					}
					wire <- body
					auth <- r.Header.Get("Authorization")
					if calls.Add(1) == 1 {
						if route == "ws_metadata_error" {
							_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"codex.rate_limits","rate_limits":[]}`))
							_ = conn.WriteMessage(websocket.TextMessage, []byte(created))
						}
						_ = conn.WriteMessage(websocket.TextMessage, []byte(first))
					} else {
						_ = conn.WriteMessage(websocket.TextMessage, []byte(forcedWSCompleted))
					}
				}
			})
			failure := reasoningRecoverySSE(created, first)
			if strings.HasSuffix(route, "400") {
				failure = encryptedDispatchResponse(400, encryptedWireError)
			}
			failure.Header.Set("X-Request-Id", "rejected-request")
			failure.Header.Set("X-Codex-Turn-State", "rejected-state")
			success := reasoningRecoverySSE(forcedWSCompleted)
			success.Header.Set("X-Request-Id", "successful-request")
			success.Header.Set("X-Codex-Turn-State", "successful-state")
			h.responses = []*http.Response{failure, success}
			c, rec := encryptedDispatchContext(t, !strings.HasPrefix(route, "http"))
			result, err := s.Forward(c.Request.Context(), c, a, []byte(`{"model":"gpt-5.1","stream":true,"metadata":{"n":9007199254740993},"input":`+input+`}`))
			require.NoError(t, err)
			require.NotNil(t, result)
			var bodies [][]byte
			if strings.HasPrefix(route, "ws") {
				require.EqualValues(t, 2, calls.Load())
				require.Zero(t, h.callCount)
				bodies = [][]byte{<-wire, <-wire}
				require.Equal(t, "Bearer test-token", <-auth)
				require.Equal(t, "Bearer test-token", <-auth)
			} else {
				require.Equal(t, 2, h.callCount)
				bodies = h.bodies
				require.Equal(t, h.reqs[0].Header.Get("Authorization"), h.reqs[1].Header.Get("Authorization"))
				require.Equal(t, "successful-request", rec.Header().Get("X-Request-Id"))
				require.Equal(t, "successful-state", rec.Header().Get("X-Codex-Turn-State"))
			}
			if !strings.HasPrefix(route, "http") {
				metrics := s.getOpenAIWSConnPool().SmartWSSnapshot().Counters
				require.EqualValues(t, 2, metrics["attempted"])
				require.EqualValues(t, 1, metrics["failed"])
				require.EqualValues(t, 1, metrics["succeeded"])
			}
			requireEncryptedWireInput(t, bodies[0], input)
			requireEncryptedWireInput(t, bodies[1], want)
			require.Equal(t, "9007199254740993", gjson.GetBytes(bodies[1], "metadata.n").Raw)
			require.Equal(t, 12, result.Usage.InputTokens)
			require.Equal(t, 7, result.Usage.OutputTokens)
			require.Equal(t, "resp_force", result.ResponseID)
			require.Equal(t, "gpt-5.1", result.UpstreamResponseModel)
			require.False(t, result.UpstreamResponseModelConflict)
			require.False(t, SmartWSFailureDelivered(c))
			require.False(t, c.GetBool(openAIRequestErrorKey))
			require.NotContains(t, rec.Body.String(), "resp_rejected")
			require.NotContains(t, rec.Body.String(), "invalid_encrypted_content")
			require.Contains(t, rec.Body.String(), "response.completed")
			require.False(t, s.getOpenAIWSStateStore().HasAnySessionInvalidEncryptedContent())
		})
	}
}

func TestReasoningRecoveryKeepsRetryFailureClassification(t *testing.T) {
	for _, smart := range []bool{false, true} {
		for _, tc := range []struct {
			name, failure string
			requestError  bool
		}{
			{"upstream_failure", `{"type":"response.failed","response":{"id":"resp_retry","status":"failed","error":{"type":"server_error","code":"server_error","status_code":503,"message":"upstream unavailable"}}}`, false},
			{"request_failure", `{"type":"response.failed","response":{"id":"resp_retry","status":"failed","error":{"type":"invalid_request_error","code":"invalid_value","status_code":400,"message":"invalid remaining input"}}}`, true},
		} {
			t.Run(map[bool]string{false: "http", true: "ws"}[smart]+"/"+tc.name, func(t *testing.T) {
				var calls atomic.Int32
				s, a, h := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
					conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
					if err != nil {
						return
					}
					defer conn.Close()
					for {
						if _, _, err := conn.ReadMessage(); err != nil {
							return
						}
						frame := encryptedWireFailed
						if calls.Add(1) > 1 {
							frame = tc.failure
						}
						_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
					}
				})
				h.responses = []*http.Response{reasoningRecoverySSE(encryptedWireFailed), reasoningRecoverySSE(tc.failure)}
				c, rec := encryptedDispatchContext(t, smart)
				_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
				require.Error(t, err)
				if smart {
					require.EqualValues(t, 2, calls.Load())
					require.Zero(t, h.callCount)
				} else {
					require.Equal(t, 2, h.callCount)
				}
				require.NotContains(t, rec.Body.String(), "invalid_encrypted_content")
				require.Equal(t, tc.requestError, isOpenAIRequestFailure(err), "the rejected first attempt must not classify the retry: %v", err)
			})
		}
	}
}

func TestReasoningRecoveryRetryBudgetAndValidCiphertext(t *testing.T) {
	for _, smart := range []bool{false, true} {
		for _, valid := range []bool{false, true} {
			name := "http"
			if smart {
				name = "ws"
			}
			if valid {
				name += "/valid"
			} else {
				name += "/still_rejected"
			}
			t.Run(name, func(t *testing.T) {
				frame := encryptedWireFailed
				if valid {
					frame = forcedWSCompleted
				}
				var calls atomic.Int32
				wire := make(chan []byte, 3)
				s, a, h := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
					conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
					if err != nil {
						return
					}
					defer conn.Close()
					for {
						_, body, err := conn.ReadMessage()
						if err != nil {
							return
						}
						calls.Add(1)
						wire <- body
						_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
					}
				})
				h.responses = []*http.Response{reasoningRecoverySSE(frame), reasoningRecoverySSE(frame)}
				c, rec := encryptedDispatchContext(t, smart)
				if valid {
					// An earlier request/account's digest cannot remove valid history
					// before the selected upstream has had a chance to accept it.
					s.getOpenAIWSStateStore().MarkSessionInvalidEncryptedContent(7, s.GenerateSessionHash(c, []byte(reasoningRecoveryBody)),
						collectOpenAIEncryptedContentDigestsRaw([]byte(reasoningRecoveryBody)), time.Minute)
				}
				_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
				wantCalls := 2
				if valid {
					wantCalls = 1
					require.NoError(t, err)
				} else {
					require.Error(t, err)
					require.Contains(t, rec.Body.String(), "invalid_encrypted_content")
					var failover *UpstreamFailoverError
					if errors.As(err, &failover) {
						require.False(t, failover.ShouldRetryNextAccount())
						require.False(t, failover.RetryableOnSameAccount)
					}
				}
				if smart {
					require.EqualValues(t, wantCalls, calls.Load())
					require.Contains(t, string(<-wire), `"encrypted_content":"broken"`)
				} else {
					require.Equal(t, wantCalls, h.callCount)
					require.Contains(t, string(h.bodies[0]), `"encrypted_content":"broken"`)
				}
			})
		}
	}
}

func TestReasoningRecoveryDoesNotReplayWorkOrPolicy(t *testing.T) {
	const usage = `{"type":"response.failed","response":{"id":"resp_force","status":"failed","error":{"code":"invalid_encrypted_content","message":"bad ciphertext"},"usage":{"input_tokens":17,"output_tokens":3}}}`
	const policy = `{"type":"response.failed","response":{"id":"resp_force","status":"failed","error":{"code":"cyber_policy","message":"encrypted content could not be verified"}}}`
	for _, tc := range []struct {
		name   string
		frames []string
		input  int
	}{
		{"text", []string{forcedWSCreated, `{"type":"response.output_text.delta","delta":"started"}`, encryptedWireFailed}, 0},
		{"tool_start", []string{`{"type":"response.output_item.added","item":{"type":"function_call","name":"charge","call_id":"c","arguments":""}}`, encryptedWireFailed}, 0},
		{"opaque_reasoning", []string{`{"type":"response.output_item.added","item":{"type":"reasoning","encrypted_content":"new-cipher","summary":[]}}`, encryptedWireFailed}, 0},
		{"opaque_message", []string{`{"type":"response.output_item.added","item":{"type":"message","role":"assistant","encrypted_content":"new-cipher","content":[]}}`, encryptedWireFailed}, 0},
		{"mislabeled_metadata", []string{`{"type":"codex.rate_limits","delta":"already started"}`, encryptedWireFailed}, 0},
		{"zero_usage", []string{`{"type":"response.failed","response":{"error":{"code":"invalid_encrypted_content"},"usage":{"input_tokens":0,"output_tokens":0}}}`}, 0},
		{"usage", []string{usage}, 17},
		{"tail_usage", []string{reasoningRecoveryError, usage}, 17},
		{"tail_zero_usage", []string{reasoningRecoveryError, strings.ReplaceAll(strings.ReplaceAll(usage, ":17", ":0"), ":3", ":0")}, 0},
		{"policy", []string{policy}, 0},
		{"tail_policy", []string{reasoningRecoveryError, policy}, 0},
	} {
		for _, smart := range []bool{false, true} {
			route := "/http"
			if smart {
				route = "/ws"
			}
			t.Run(tc.name+route, func(t *testing.T) {
				var calls atomic.Int32
				s, a, h := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
					conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
					if err != nil {
						return
					}
					defer conn.Close()
					_, _, _ = conn.ReadMessage()
					calls.Add(1)
					for _, frame := range tc.frames {
						_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
					}
					_, _, _ = conn.ReadMessage()
				})
				h.responses = []*http.Response{reasoningRecoverySSE(tc.frames...), reasoningRecoverySSE(forcedWSCompleted)}
				c, _ := encryptedDispatchContext(t, smart)
				result, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
				require.Error(t, err)
				if smart {
					require.EqualValues(t, 1, calls.Load())
					require.Zero(t, h.callCount)
				} else {
					require.Equal(t, 1, h.callCount)
				}
				if tc.input > 0 {
					require.NotNil(t, result)
					require.Equal(t, tc.input, result.Usage.InputTokens)
				}
			})
		}
	}
}

func TestReasoningRecoveryLeavesOtherRequestPolicies(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"continuation", strings.TrimSuffix(reasoningRecoveryBody, "}") + `,"previous_response_id":"resp_existing"}`},
		{"background", strings.TrimSuffix(reasoningRecoveryBody, "}") + `,"background":true}`},
		{"compaction_only", `{"model":"gpt-5.1","stream":true,"input":[{"type":"compaction","encrypted_content":"keep"}]}`},
		{"message_only", `{"model":"gpt-5.1","stream":true,"input":[{"type":"message","role":"assistant","encrypted_content":"keep"}]}`},
		{"passthrough", reasoningRecoveryBody},
		{"oauth_continuation", strings.TrimSuffix(reasoningRecoveryBody, "}") + `,"previous_response_id":"resp_existing"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, a, h := forcedWSService(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected WS dial") })
			a.Extra["openai_passthrough"] = tc.name == "passthrough"
			if tc.name == "oauth_continuation" {
				a.Type = AccountTypeOAuth
				a.Credentials = map[string]any{"access_token": "synthetic-token", "chatgpt_account_id": "workspace"}
			}
			h.responses = []*http.Response{encryptedDispatchResponse(400, encryptedWireError)}
			c, _ := encryptedDispatchContext(t, false)
			_, err := s.Forward(c.Request.Context(), c, a, []byte(tc.body))
			require.Error(t, err)
			require.Equal(t, 1, h.callCount)
			if tc.name != "oauth_continuation" {
				requireEncryptedWireInput(t, h.bodies[0], gjson.Get(tc.body, "input").Raw)
			}
			require.Contains(t, string(h.bodies[0]), "encrypted_content")
		})
	}
}

func TestReasoningRecoveryHTTPAmbiguousTailIsNotRetried(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	go func() { _, _ = io.WriteString(writer, "data: "+reasoningRecoveryError+"\n\n") }()
	s, a, h := forcedWSService(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected WS dial") })
	h.responses = []*http.Response{{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: reader}}
	c, rec := encryptedDispatchContext(t, false)
	_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
	require.Error(t, err)
	require.Equal(t, 1, h.callCount)
	require.Contains(t, rec.Body.String(), "invalid_encrypted_content")
}

func TestReasoningRecoveryCanceledRequestIsNotRetried(t *testing.T) {
	var cancel context.CancelFunc
	var calls atomic.Int32
	s, a, _ := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
		calls.Add(1)
		cancel()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(encryptedWireFailed))
	})
	c, _ := encryptedDispatchContext(t, true)
	requestCtx, requestCancel := context.WithCancel(c.Request.Context())
	cancel = requestCancel
	defer cancel()
	c.Request = c.Request.WithContext(requestCtx)
	_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
	require.Error(t, err)
	require.EqualValues(t, 1, calls.Load())
}

func TestReasoningRecoveryOnlyExplicitCiphertextErrors(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		recover       bool
	}{
		{"top_level", `{"type":"error","code":"invalid_encrypted_content","message":"invalid input"}`, true},
		{"signature", `{"type":"error","error":{"code":"thinking_signature_invalid","message":"The encrypted content could not be verified. Reason: Encrypted content could not be decrypted or parsed."}}`, true},
		{"code_quoted_in_other_error", `{"type":"error","error":{"code":"invalid_value","message":"echoed user text: invalid_encrypted_content"}}`, false},
		{"unrelated_400", `{"type":"error","error":{"code":"invalid_value","message":"bad model"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, a, h := forcedWSService(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected WS dial") })
			h.responses = []*http.Response{reasoningRecoverySSE(tc.failure), reasoningRecoverySSE(forcedWSCompleted)}
			c, _ := encryptedDispatchContext(t, false)
			_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
			if tc.recover {
				require.NoError(t, err)
				require.Equal(t, 2, h.callCount)
			} else {
				require.Error(t, err)
				require.Equal(t, 1, h.callCount)
			}
		})
	}
}

func TestReasoningRecoveryOAuthKeepsSelectedWorkspace(t *testing.T) {
	for _, smart := range []bool{false, true} {
		t.Run(map[bool]string{false: "http", true: "ws"}[smart], func(t *testing.T) {
			var calls atomic.Int32
			wire := make(chan []byte, 3)
			headers := make(chan http.Header, 3)
			s, a, h := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				conn, err := forcedWSUpgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					_, body, err := conn.ReadMessage()
					if err != nil {
						return
					}
					wire <- body
					headers <- r.Header.Clone()
					frame := encryptedWireFailed
					if calls.Add(1) > 1 {
						frame = forcedWSCompleted
					}
					_ = conn.WriteMessage(websocket.TextMessage, []byte(frame))
				}
			})
			a.Type = AccountTypeOAuth
			a.Credentials = map[string]any{"access_token": "synthetic-token", "chatgpt_account_id": "selected-workspace"}
			h.responses = []*http.Response{reasoningRecoverySSE(reasoningRecoveryError, encryptedWireFailed), reasoningRecoverySSE(forcedWSCompleted)}
			c, rec := encryptedDispatchContext(t, smart)
			_, err := s.Forward(c.Request.Context(), c, a, []byte(reasoningRecoveryBody))
			require.NoError(t, err)
			var bodies [][]byte
			var sentHeaders []http.Header
			if smart {
				require.EqualValues(t, 2, calls.Load())
				bodies = [][]byte{<-wire, <-wire}
				sentHeaders = []http.Header{<-headers, <-headers}
			} else {
				require.Equal(t, 2, h.callCount)
				bodies = h.bodies
				sentHeaders = []http.Header{h.reqs[0].Header, h.reqs[1].Header}
			}
			for _, header := range sentHeaders {
				require.Equal(t, "selected-workspace", header.Get("ChatGPT-Account-ID"))
				require.Equal(t, "Bearer synthetic-token", header.Get("Authorization"))
			}
			require.Contains(t, string(bodies[0]), `"encrypted_content":"broken"`)
			require.NotContains(t, string(bodies[1]), `"encrypted_content":"broken"`)
			require.Contains(t, string(bodies[1]), "keep this input")
			require.NotContains(t, rec.Body.String(), "invalid_encrypted_content")
			require.Contains(t, rec.Body.String(), "response.completed")
		})
	}
}
