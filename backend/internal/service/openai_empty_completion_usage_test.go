//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIHTTPEmptyCompletionPreservesUsageWithoutReplay(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			progressive string
			output      string
			usage       string
			wantInput   int
			wantOutput  int
			wantRetry   bool
		}{
			{name: "reasoning_terminal_usage", output: `[{"type":"reasoning","encrypted_content":"opaque","summary":[]}]`, usage: `,"usage":{"input_tokens":40,"output_tokens":9}`, wantInput: 40, wantOutput: 9},
			{name: "reasoning_zero_usage", output: `[{"type":"reasoning","summary":[]}]`, usage: `,"usage":{"input_tokens":0,"output_tokens":0}`},
			{name: "reasoning_progressive_usage", progressive: "data: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":40,\"output_tokens\":9}}}\n\n", output: `[{"type":"reasoning","summary":[]}]`, wantInput: 40, wantOutput: 9},
			{name: "reasoning_progressive_zero_usage", progressive: "data: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n", output: `[{"type":"reasoning","summary":[]}]`},
			{name: "empty_without_usage_can_failover", output: `[]`, wantRetry: true},
		} {
			t.Run(fmt.Sprintf("passthrough=%v/%s", passthrough, tc.name), func(t *testing.T) {
				terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_empty_usage","model":"gpt-5.1","status":"completed","output":%s%s}}`, tc.output, tc.usage)
				upstream := &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_empty_usage"}},
					Body:       io.NopCloser(strings.NewReader(tc.progressive + "data: " + terminal + "\n\n")),
				}}
				svc := newOpenAIImageGenerationControlTestService(upstream)
				c, recorder := newOpenAIImageGenerationControlTestContext(true, "acceptance")
				account := newOpenAIImageGenerationControlTestAccount()
				account.Extra = map[string]any{"openai_passthrough": passthrough, "openai_responses_mode": "force_responses"}
				result, err := svc.Forward(context.Background(), c, account, []byte(`{"model":"gpt-5.1","stream":true,"input":"hello"}`))
				require.Error(t, err)
				var failure *UpstreamFailoverError
				require.True(t, errors.As(err, &failure))
				require.Equal(t, http.StatusBadGateway, failure.StatusCode)
				require.Equal(t, tc.wantRetry, failure.ShouldRetryNextAccount())
				require.False(t, failure.RetryableOnSameAccount)
				require.Empty(t, recorder.Body.String(), "an empty success must never reach the client")
				require.Len(t, upstream.requests, 1)
				if tc.wantRetry {
					require.Nil(t, result)
					return
				}
				require.NotNil(t, result, "failed billable work must reach the handler for accounting")
				require.Equal(t, tc.wantInput, result.Usage.InputTokens)
				require.Equal(t, tc.wantOutput, result.Usage.OutputTokens)
				require.Equal(t, "resp_empty_usage", result.ResponseID)
				require.Equal(t, "req_empty_usage", result.RequestID)
				require.True(t, failure.PreserveUpstreamError)
				require.NotContains(t, string(failure.ResponseBody), "without usage")
			})
		}
	}
}
