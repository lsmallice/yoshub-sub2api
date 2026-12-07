package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func requestErrorFixture(t *testing.T, eventType string, fields map[string]any) []byte {
	t.Helper()
	var envelope map[string]any
	if eventType == "response.failed" {
		envelope = map[string]any{"type": eventType, "response": map[string]any{
			"id": "resp_error_contract", "status": "failed", "error": fields,
			"usage":        map[string]any{"input_tokens": 17, "output_tokens": 3},
			"service_tier": "priority", "model": "gpt-5.1",
		}}
	} else {
		envelope = map[string]any{"type": "error", "error": fields}
	}
	body, err := json.Marshal(envelope)
	require.NoError(t, err)
	return body
}

func TestRequestErrorContractClassification(t *testing.T) {
	for _, typ := range []string{"error", "response.failed"} {
		for _, tc := range []struct {
			name   string
			fields map[string]any
			want   bool
		}{
			{"image_format", map[string]any{"message": "input_image image_url unsupported image format: unknown"}, true},
			{"image_size", map[string]any{"message": "The image you provided requires 35721 patches after processing, exceeding the limit of 30000. Please resize the image and try again."}, true},
			{"file_404", map[string]any{"code": "", "message": "Error while downloading file. Upstream status code: 404."}, true},
			{"context", map[string]any{"code": "upstream_error", "message": "Your input exceeds the context window of this model. Please adjust your input and try again."}, true},
			{"schema", map[string]any{"type": "invalid_request_error", "code": "invalid_value", "param": "tools[0]", "message": "Invalid schema for function"}, true},
			{"suggests_retry", map[string]any{"type": "invalid_request_error", "message": "Invalid image, please retry with a valid image"}, true},
			{"rate_limit_429", map[string]any{"type": "invalid_request_error", "status": 429, "code": "rate_limit_exceeded"}, false},
			{"expired", map[string]any{"type": "invalid_request_error", "message": "Your authentication token has expired. Please try refreshing it."}, false},
			{"auth", map[string]any{"type": "invalid_request_error", "status_code": 401, "message": "bad image"}, false},
			{"quota", map[string]any{"type": "invalid_request_error", "code": "insufficient_quota"}, false},
			{"model", map[string]any{"type": "invalid_request_error", "code": "model_not_found"}, false},
			{"overload", map[string]any{"type": "invalid_request_error", "message": "Our servers are currently overloaded. Please try again later."}, false},
			{"concurrent_limit", map[string]any{"type": "invalid_request_error", "message": "Too many concurrent requests"}, false},
			{"transient400", map[string]any{"type": "invalid_request_error", "message": "An error occurred while processing your request"}, false},
			{"explicit503", map[string]any{"type": "invalid_request_error", "status": 503, "message": "Error while downloading file."}, false},
			{"unknown", map[string]any{"message": "upstream rejected request"}, false},
			{"cyber", map[string]any{"type": "invalid_request_error", "code": "cyber_policy", "message": "This content was flagged for possible cybersecurity risk."}, false},
			{"bio", map[string]any{"type": "invalid_request_error", "code": "bio_policy", "message": "This content was flagged for possible biological risk."}, false},
		} {
			t.Run(typ+"/"+tc.name, func(t *testing.T) {
				payload := requestErrorFixture(t, typ, tc.fields)
				require.Equal(t, tc.want, isOpenAIDeterministicRequestError(0, payload))
				if !tc.want {
					return
				}
				require.Equal(t, 400, openAIStreamFailureStatus(payload, ""))
				require.False(t, openAIStreamFailedEventShouldFailover(payload, ""))
				require.False(t, openAIStreamErrorEventShouldFailover(payload, ""))
				a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"pool_mode": true, "pool_mode_retry_status_codes": []any{400}}}
				require.False(t, openAIStreamFailedEventRetryableOnSameAccount(a, payload, ""))
				require.False(t, shouldFailoverOpenAIPassthroughResponse(a, 400, payload))
				svc := &OpenAIGatewayService{}
				require.False(t, svc.shouldFailoverOpenAIUpstreamResponse(a, 400, "", payload))
				require.False(t, svc.handleOpenAIAccountUpstreamError(context.Background(), a, 400, nil, payload))
				out, changed := normalizeOpenAIRequestError(payload)
				require.True(t, changed)
				path := "error"
				if typ == "response.failed" {
					path = "response.error"
					require.JSONEq(t, gjson.GetBytes(payload, "response.usage").Raw, gjson.GetBytes(out, "response.usage").Raw)
					require.Equal(t, "priority", gjson.GetBytes(out, "response.service_tier").String())
				}
				require.Equal(t, "invalid_request_error", gjson.GetBytes(out, path+".type").String())
				require.EqualValues(t, 400, gjson.GetBytes(out, path+".status_code").Int())
				require.Equal(t, tc.fields["message"], gjson.GetBytes(out, path+".message").String())
			})
		}
	}
	require.False(t, isOpenAIDeterministicRequestError(0, []byte(`{"type":"response.failed","response":{"error":{"message":"unknown"},"output":[{"text":"input_image image_url unsupported image format: unknown"}]}}`)))
}

func TestRequestErrorContractHealthAndRetry(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	payload := requestErrorFixture(t, "response.failed", map[string]any{"message": "Error while downloading file."})
	markOpenAIRequestError(c, 400, payload)
	err := wrapOpenAIRequestFailure(c, &UpstreamFailoverError{StatusCode: 502, ResponseBody: payload, RetryableOnSameAccount: true})
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, 400, failure.StatusCode)
	require.False(t, failure.ShouldRetryNextAccount())
	require.False(t, failure.RetryableOnSameAccount)
	require.False(t, failure.ShouldReportAccountScheduleFailure())
	_, _, health := classifyOpenAIAPIKeyHealthFailure(fmt.Errorf("wrapped: %w", err))
	require.False(t, health)
	// A nil service would panic if the request error reached scheduler/health.
	var svc *OpenAIGatewayService
	require.False(t, svc.ReportOpenAIAccountScheduleResult(&Account{ID: 1}, "gpt-5.1", false, nil, err))
	c.Set(openAIRequestErrorKey, false)
	other := errors.New("network failure")
	require.Same(t, other, wrapOpenAIRequestFailure(c, other))
}

func TestRequestErrorContractBufferedSSE(t *testing.T) {
	for _, passthrough := range []bool{false, true} {
		for _, typ := range []string{"error", "response.failed"} {
			t.Run(fmt.Sprintf("passthrough=%v/%s", passthrough, typ), func(t *testing.T) {
				payload := requestErrorFixture(t, typ, map[string]any{"type": "invalid_request_error", "code": "invalid_value", "param": "input", "message": "invalid image"})
				body := []byte("event: " + typ + "\ndata: " + string(payload) + "\n\n")
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				svc := &OpenAIGatewayService{}
				a := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}}
				var err error
				if passthrough {
					_, err = svc.handlePassthroughSSEToJSON(resp, c, a, body, "gpt-5.1", "gpt-5.1")
				} else {
					_, err = svc.handleSSEToJSON(resp, c, a, body, "gpt-5.1", "gpt-5.1")
				}
				require.True(t, isOpenAIRequestFailure(err))
				require.Equal(t, 400, rec.Code)
				require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
				require.Equal(t, "invalid_value", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
				require.Equal(t, "input", gjson.GetBytes(rec.Body.Bytes(), "error.param").String())
			})
		}
	}
}
