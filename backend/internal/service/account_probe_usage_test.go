//go:build unit

package service

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type riskUsageWriter struct {
	UsageLogRepository // Customer usage methods panic if accidentally called.
	rows               map[string]AccountProbeUsage
	writes             int
	uncertain          bool
}

func (w *riskUsageWriter) CreateAccountProbeUsage(ctx context.Context, row *AccountProbeUsage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.writes++
	if w.rows == nil {
		w.rows = map[string]AccountProbeUsage{}
	}
	w.rows[row.RequestID] = *row
	if w.uncertain {
		w.uncertain = false
		return errors.New("uncertain commit")
	}
	return nil
}

func TestRiskProbeRecordsEachAttemptWithoutCustomerBilling(t *testing.T) {
	writer := &riskUsageWriter{uncertain: true}
	body := `data: {"type":"response.completed","response":{"status":"completed","service_tier":"default","usage":{"input_tokens":200,"output_tokens":40,"input_tokens_details":{"cached_tokens":120}},"output":[{"type":"message","content":[{"type":"output_text","text":"21"}]}]}}` + "\n\n"
	up := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, body), newJSONResponse(429, `{}`)}}
	bs := NewBillingService(&config.Config{}, nil)
	s := &AccountTestService{httpUpstream: up, openaiGatewayService: &OpenAIGatewayService{usageLogRepo: writer, billingService: bs}}
	a := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 3, Credentials: map[string]any{"access_token": "test-token"}}
	c := DefaultAccountRiskConfig()
	ctx := context.WithValue(context.Background(), risk401GroupKey{}, int64(7))
	result, err := s.RunRiskProbe(ctx, a, c)
	require.NoError(t, err)
	require.True(t, result.Completed)
	require.Len(t, writer.rows, 1)
	require.Equal(t, 2, writer.writes, "uncertain persistence retries the same ID")
	for _, row := range writer.rows {
		require.Equal(t, int64(9), row.AccountID)
		require.Equal(t, int64(7), row.GroupID)
		require.Equal(t, 80, row.InputTokens)
		require.Equal(t, 120, row.CacheReadTokens)
		require.Equal(t, 40, row.OutputTokens)
		require.Greater(t, row.TotalCost, 0.0)
		require.NotNil(t, row.AccountStatsCost)
		expected := tryModelFilePricing(bs, row.UpstreamModel, UsageTokens{InputTokens: 80, OutputTokens: 40, CacheReadTokens: 120}, "default", row.CreatedAt, false, c.ReasoningEffort)
		require.Equal(t, expected, row.AccountStatsCost)
	}
	_, err = s.RunRiskProbe(ctx, a, c)
	require.Error(t, err)
	require.Len(t, writer.rows, 2, "a real retry counts as another attempt")
	for _, row := range writer.rows {
		if row.UpstreamStatus == 429 {
			require.Zero(t, row.TotalCost)
			require.Zero(t, row.InputTokens)
		}
	}
	a.Credentials = nil
	_, err = s.RunRiskProbe(ctx, a, c)
	require.Error(t, err)
	require.Len(t, writer.rows, 2, "local missing credentials is not a sent request")
	require.Len(t, up.requests, 2)
}

func TestRiskProbeChatReadsTrailingUsageAndFailedUsage(t *testing.T) {
	for _, tc := range []struct {
		name, body            string
		chat, json, completed bool
		input, output, cached int
	}{
		{"chat trailing", "data: " + `{"choices":[{"delta":{"content":"21"},"finish_reason":"stop"}]}` + "\n\ndata: " + `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":20}}}` + "\n\ndata: [DONE]\n\n", true, false, true, 30, 2, 20},
		{"chat truncated with trailing usage", "data: " + `{"choices":[{"delta":{"content":"21"},"finish_reason":"length"}]}` + "\n\ndata: " + `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":2}}` + "\n\ndata: [DONE]\n\n", true, false, false, 30, 2, 0},
		{"chat JSON", `{"choices":[{"message":{"content":"21"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":2}}`, true, true, true, 30, 2, 0},
		{"partial", "data: " + `{"type":"response.incomplete","response":{"status":"incomplete","usage":{"input_tokens":30,"output_tokens":8,"input_tokens_details":{"cached_tokens":10}}}}` + "\n\n", false, false, false, 30, 8, 10},
		{"failed", "data: " + `{"type":"response.failed","response":{"status":"failed","usage":{"input_tokens":30,"output_tokens":8}}}` + "\n\n", false, false, false, 30, 8, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseRiskProbeResponse(strings.NewReader(tc.body), tc.chat, tc.json)
			if tc.completed {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, tc.completed, r.Completed)
			require.True(t, r.UsageReported)
			require.Equal(t, tc.input, r.InputTokens)
			require.Equal(t, tc.output, r.OutputTokens)
			require.Equal(t, tc.cached, r.CacheReadTokens)
		})
	}
}

func TestRiskProbeChatRequestsUsage(t *testing.T) {
	writer := &riskUsageWriter{}
	up := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, "data: "+`{"choices":[{"delta":{"content":"21"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")}}
	s := &AccountTestService{httpUpstream: up, cfg: &config.Config{}, openaiGatewayService: &OpenAIGatewayService{usageLogRepo: writer}}
	a := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test"}, Extra: map[string]any{"openai_passthrough": false, "openai_compatibility_mode": "chat_completions"}}
	// Call the chat branch directly so account protocol defaults cannot mask it.
	call := &riskProbeCall{config: DefaultAccountRiskConfig()}
	ctx := context.WithValue(context.Background(), riskProbeContextKey{}, call)
	w := httptest.NewRecorder()
	gc, _ := gin.CreateTestContext(w)
	gc.Request = (&http.Request{}).WithContext(ctx)
	require.NoError(t, s.testOpenAIChatCompletionsConnection(gc, a, "gpt-5", "21", "https://api.openai.com", "test"))
	raw, err := io.ReadAll(up.requests[0].Body)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(raw, "stream_options.include_usage").Bool())
	s.recordRiskProbeUsage(ctx, a, call)
	require.Len(t, writer.rows, 1)
}

func TestRiskProbeUsageSurvivesCanceledRequest(t *testing.T) {
	writer := &riskUsageWriter{}
	s := &AccountTestService{openaiGatewayService: &OpenAIGatewayService{usageLogRepo: writer}}
	call := &riskProbeCall{config: DefaultAccountRiskConfig()}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), riskProbeContextKey{}, call))
	startRiskProbeAttempt(ctx, "gpt-5", "/v1/responses")
	cancel()
	s.recordRiskProbeUsage(ctx, &Account{ID: 1}, call)
	require.Len(t, writer.rows, 1)
}
