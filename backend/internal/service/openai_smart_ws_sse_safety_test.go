//go:build unit

package service

import (
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise Forward with loopback mocks and verify failed usage survives even
// when the event name is supplied by SSE rather than the JSON body.
func TestSmartWSSafetyDetailsWithSSEEventName(t *testing.T) {
	for _, jsonType := range []bool{true, false} {
		name := "event_name_only"
		if jsonType {
			name = "json_type_present"
		}
		t.Run(name, func(t *testing.T) {
			svc, account, transport := forcedWSService(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUpgradeRequired)
			})
			failed := `{"response":{"id":"resp_review_safety","status":"failed","model":"gpt-5.1","usage":{"input_tokens":17,"output_tokens":3},"error":{"code":"review_fixture","message":"synthetic failure","misalignment":{"reason":"PRIVATE_REVIEW_SENTINEL"}}}}`
			if jsonType {
				failed = `{"type":"response.failed",` + failed[1:]
			}
			created := `{"type":"response.created","response":{"id":"resp_review_safety","status":"in_progress","model":"gpt-5.1"}}`
			delta := `{"type":"response.output_text.delta","response_id":"resp_review_safety","output_index":0,"content_index":0,"delta":"hello"}`
			wire := "data: " + created + "\n\ndata: " + delta + "\n\nevent: response.failed\ndata: " + failed + "\n\n"
			transport.responses = []*http.Response{{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire))}}
			c, rec := forcedWSContext(t, "/v1/responses", 1, "synthetic-review")
			result, err := svc.Forward(c.Request.Context(), c, account, []byte(`{"model":"gpt-5.1","stream":true,"input":"synthetic review"}`))
			require.Error(t, err)
			require.Equal(t, 1, transport.callCount, "a failed generation must not be replayed")
			require.NotNil(t, result)
			require.Equal(t, 17, result.Usage.InputTokens)
			require.Equal(t, 3, result.Usage.OutputTokens)
			t.Logf("json_type=%t safety_detail_visible=%t downstream_bytes=%d", jsonType, strings.Contains(rec.Body.String(), "PRIVATE_REVIEW_SENTINEL"), rec.Body.Len())
			require.NotContains(t, rec.Body.String(), "PRIVATE_REVIEW_SENTINEL", "private safety review details must never reach the client")
			require.Contains(t, rec.Body.String(), "review_fixture", "preserve the original public error code")
		})
	}
}

func TestSmartWSHTTPFallbackConnectionResetDoesNotReplay(t *testing.T) {
	svc, account, transport := forcedWSService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
	})
	transport.responses = []*http.Response{openAIResetRetryStreamResponse("fallback-reset",
		&openAIStreamReadThenErrorCloser{reader: strings.NewReader(""), err: syscall.ECONNRESET})}
	c, _ := forcedWSContext(t, "/v1/responses", 1, "fallback-reset")
	_, err := svc.Forward(c.Request.Context(), c, account, []byte(`{"model":"gpt-5.1","stream":true,"input":"hi"}`))
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, 1, transport.callCount)
	require.False(t, failure.ShouldRetryNextAccount())
	require.False(t, failure.ConnectionResetBeforeOutput)
}
