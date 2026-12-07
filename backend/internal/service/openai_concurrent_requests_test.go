//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const concurrentRequestsWrappedFixture = `{"type":"error","error":{"type":"authentication_error","code":null,"message":"authentication failed (status=503): {\"error\":\"Too many concurrent requests\"}"}}`

func TestOpenAIConcurrentRequestsMessageOnly(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		match      bool
	}{
		{"observed wrapper", concurrentRequestsWrappedFixture, true},
		{"plain", "Too many concurrent requests", true},
		{"string error", `{"error":"Too many concurrent requests"}`, true},
		{"unknown code and type", `{"error":{"code":"new_code","type":"new_type","message":"Too many concurrent requests, please retry later"}}`, true},
		{"changed nested status", `{"error":{"message":"authentication failed (status=429): Too many concurrent requests"}}`, true},
		{"case", `{"response":{"error":{"message":"TOO MANY CONCURRENT REQUESTS"}}}`, true},
		{"flat", `{"message":"Too many concurrent requests"}`, true},
		{"detail", `{"detail":"Too many concurrent requests"}`, true},
		{"normal auth", `{"error":{"type":"authentication_error","message":"Token expired"}}`, false},
		{"revoked", `{"error":{"code":"token_revoked","message":"Token revoked"}}`, false},
		{"similar words", `{"error":{"message":"Too many requests"}}`, false},
		{"output echo", `{"error":{"message":"bad token"},"response":{"output":[{"text":"Too many concurrent requests"}]}}`, false},
		{"metadata echo", `{"error":{"type":"authentication_error"},"metadata":{"message":"Too many concurrent requests"}}`, false},
		{"malformed echo", `{"output":"Too many concurrent requests"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.match, isOpenAIConcurrentRequestLimit([]byte(tc.body)))
			for _, status := range []int{400, 401, 403, 429, 500, 502, 503, 529} {
				want := status
				if tc.match {
					want = http.StatusServiceUnavailable
				}
				require.Equal(t, want, openAIConcurrentRequestStatus(status, []byte(tc.body)))
			}
		})
	}
}

func TestOpenAIConcurrentRequestsHTTPUsesOrdinary503Policy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, accountType := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
		for _, passthrough := range []bool{false, true} {
			for _, poolStatus := range []int{0, 401, 503} {
				for _, upstreamStatus := range []int{400, 401, 403, 429, 500, 503, 529} {
					t.Run(fmt.Sprintf("%s/pass=%t/pool=%d/status=%d", accountType, passthrough, poolStatus, upstreamStatus), func(t *testing.T) {
						repo := &rateLimitAccountRepoStub{}
						invalidator := &tokenCacheInvalidatorRecorder{}
						rate := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
						rate.SetTokenCacheInvalidator(invalidator)
						upstream := &httpUpstreamSequenceRecorder{responses: []*http.Response{newJSONResponse(upstreamStatus, concurrentRequestsWrappedFixture)}}
						svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, rateLimitService: rate}
						account := &Account{ID: 12, Platform: PlatformOpenAI, Type: accountType, Status: StatusActive, Schedulable: true, Concurrency: 1,
							Credentials: map[string]any{"api_key": "test-key", "access_token": "test-token", "refresh_token": "test-refresh", "chatgpt_account_id": "test-id", "pool_mode": poolStatus != 0, "pool_mode_retry_status_codes": []any{float64(poolStatus)}},
							Extra:       map[string]any{"openai_passthrough": passthrough}}
						rec := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(rec)
						c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
						_, err := svc.Forward(c.Request.Context(), c, account, []byte(`{"model":"gpt-5.2","stream":false,"instructions":"test","input":"hello"}`))
						require.Error(t, err)
						// OAuth passthrough retains its existing direct-503 response.
						wantFailover := !passthrough || accountType == AccountTypeAPIKey
						if wantFailover {
							var failure *UpstreamFailoverError
							require.ErrorAs(t, err, &failure)
							require.Equal(t, 503, failure.StatusCode)
							require.Equal(t, accountType == AccountTypeAPIKey && poolStatus == 503, failure.RetryableOnSameAccount)
							require.False(t, failure.RequestScopedTransient)
							require.Zero(t, failure.SameAccountRetryMax)
							require.False(t, c.Writer.Written())
						} else {
							require.Equal(t, 503, rec.Code)
							require.NotContains(t, rec.Body.String(), "authentication")
						}
						require.Equal(t, 1, upstream.callCount)
						require.Zero(t, repo.tempCalls)
						require.Zero(t, repo.setErrorCalls)
						require.Zero(t, repo.rateLimitedCalls)
						require.Empty(t, invalidator.accounts)
					})
				}
			}
		}
	}
}

func TestOpenAIConcurrentRequestsCustom503RuleStillApplies(t *testing.T) {
	for _, policyOnly := range []bool{false, true} {
		t.Run(fmt.Sprint(policyOnly), func(t *testing.T) {
			repo := &rateLimitAccountRepoStub{}
			invalidator := &tokenCacheInvalidatorRecorder{}
			rate := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			rate.SetTokenCacheInvalidator(invalidator)
			account := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"refresh_token": "rt", "temp_unschedulable_enabled": true,
				"temp_unschedulable_rules": []any{map[string]any{"error_code": 503, "keywords": []any{openAIConcurrentRequestsMessage}, "duration_minutes": 2, "scope": "account"}},
			}}
			if policyOnly {
				require.Equal(t, ErrorPolicyTempUnscheduled, rate.CheckErrorPolicy(context.Background(), account, 401, []byte(concurrentRequestsWrappedFixture)))
			} else {
				require.True(t, rate.HandleUpstreamError(context.Background(), account, 401, nil, []byte(concurrentRequestsWrappedFixture)))
			}
			require.Equal(t, 1, repo.tempCalls)
			require.Zero(t, repo.setErrorCalls)
			require.Empty(t, invalidator.accounts)
		})
	}
}

func TestOpenAIConcurrentRequestsRiskObserves503(t *testing.T) {
	for _, customRule := range []bool{false, true} {
		t.Run(fmt.Sprint(customRule), func(t *testing.T) {
			risk, store, accounts, _, _ := riskHarness()
			r := store.state.Rules[7]
			r.Config.Notify401Enabled = true
			r.Config.CustomErrorEnabled, r.Config.CustomErrorThreshold = customRule, 2
			r.Config.CustomErrorRules = []AccountRiskErrorMatch{{Status: 503, Keyword: openAIConcurrentRequestsMessage}}
			risk.counter429 = &risk429TestCounter{}
			gw := &OpenAIGatewayService{accountRisk: risk}
			a := &accounts.pool[0]
			ctx := context.Background()
			resp := newJSONResponse(401, concurrentRequestsWrappedFixture)
			gw.observeRiskHTTP(ctx, a, resp)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, concurrentRequestsWrappedFixture, string(body), "raw diagnostics are preserved")
			require.NoError(t, resp.Body.Close())
			gw.observeRiskHandshake(ctx, a, 401, body)
			gw.newAccountRiskModelObserver(ctx, nil, a, "gpt-5.2").ObserveOpenAI(body, "error")
			if customRule {
				require.Equal(t, []int64{a.ID}, store.stopped)
				require.Len(t, r.Events, 1)
				require.Equal(t, "custom_error", r.Events[0].Kind)
			} else {
				require.Empty(t, r.Events)
				require.Empty(t, store.stopped)
				// Actual 401 still emits its normal incident after body consumption.
				real := newJSONResponse(401, `{"error":{"message":"invalid token"}}`)
				gw.observeRiskHTTP(ctx, a, real)
				_, err = io.ReadAll(real.Body)
				require.NoError(t, err)
				require.NoError(t, real.Body.Close())
				require.Len(t, r.Events, 1)
			}
		})
	}
}

func TestOpenAIConcurrentRequestsProbeDoesNotDisableCredential(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			account := &Account{ID: 80, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token"}}
			repo := &openAIAccountTestRepo{}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(401, concurrentRequestsWrappedFixture)}}}
			c, _ := newTestContext()
			err := svc.testOpenAIAccountConnection(c, account, "gpt-5.4", "", "")
			require.ErrorContains(t, err, "503")
			require.Zero(t, repo.setErrorID)
			call := &riskProbeCall{credentialOwner: account, config: AccountRiskConfig{Probe401Enabled: enabled, Model: "gpt-5.4"}}
			require.Error(t, svc.finishRiskProbeResponse(context.Background(), account.ID, call, newJSONResponse(401, concurrentRequestsWrappedFixture), false))
			require.Equal(t, 503, call.result.UpstreamStatus)
			require.Nil(t, call.result.auth401)
		})
	}
}

func TestOpenAIConcurrentRequestsStreamClassificationAndClientUsage(t *testing.T) {
	body := []byte(concurrentRequestsWrappedFixture)
	require.Equal(t, 503, openAIStreamFailedEventSemanticStatus(body, ""))
	require.Equal(t, 503, openAIStreamFailureStatus(body, ""))
	require.Equal(t, 503, openAIWSPayloadTransientStatus(body))
	require.Equal(t, 503, openAIWSErrorHTTPStatus(body))
	require.Equal(t, 503, openAIHTTPWSEventErrorStatus(body))
	require.True(t, openAIStreamErrorEventShouldFailover(body, ""))
	require.False(t, explicitStream401(body))
	require.False(t, openAIStreamCredentialAuthFailure(body))
	require.False(t, isOpenAIRequestScopedCapacityShed("", body))
	require.Equal(t, classifySmartWSHandshake(503, body), classifySmartWSHandshake(401, body))
	for _, passthrough := range []bool{false, true} {
		t.Run(fmt.Sprint(passthrough), func(t *testing.T) {
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			a := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("event: error\ndata: " + string(body) + "\n\n"))}
			var err error
			if passthrough {
				_, err = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, a, time.Now(), "gpt-5.2", "gpt-5.2")
			} else {
				_, err = svc.handleStreamingResponse(c.Request.Context(), resp, c, a, time.Now(), "gpt-5.2", "gpt-5.2")
			}
			var failure *UpstreamFailoverError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, 503, failure.StatusCode)
			require.False(t, failure.RequestScopedTransient)
			require.True(t, failure.RetryableOnSameAccount, "stream 503 keeps the existing bounded retry policy")
		})
	}
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(body, &envelope))
	failed, err := json.Marshal(map[string]any{"type": "response.failed", "response": map[string]any{"id": "resp_used", "status": "failed", "usage": map[string]int{"input_tokens": 9, "output_tokens": 2}, "error": envelope["error"], "output": []any{map[string]string{"type": "message", "id": "msg_1"}}}})
	require.NoError(t, err)
	require.False(t, smartWSIsExplicitTemporaryRejection(failed))
	status, client := smartWSClientError(nil, &Account{Platform: PlatformOpenAI}, 401, failed)
	require.Equal(t, 503, status)
	require.NotContains(t, string(client), "authentication")
	require.EqualValues(t, 9, gjson.GetBytes(client, "response.usage.input_tokens").Int())
	require.Equal(t, "resp_used", gjson.GetBytes(client, "response.id").String())
	require.Equal(t, "failed", gjson.GetBytes(client, "response.status").String())
	require.EqualValues(t, 503, gjson.GetBytes(client, "response.error.status_code").Int())
	require.True(t, smartWSPayloadHasWork(failed), "classification must not discard usage/output from the original")
}

func TestOpenAIConcurrentRequestsCompatibilityUsesOrdinary503Policy(t *testing.T) {
	for _, code := range []string{"new_code", "invalid_api_key", "invalid_request_error", "server_is_overloaded"} {
		t.Run(code, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"type":"response.failed","response":{"error":{"code":%q,"type":"invalid_request_error","message":"Too many concurrent requests"}}}`, code))
			require.True(t, openAIStreamFailedEventShouldFailover(body, ""))
			require.Equal(t, 503, openAIStreamFailureStatus(body, ""))
			require.False(t, isOpenAIUpstreamCapacityShedEvent(body))
			a := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			svc := &OpenAIGatewayService{}
			c, _ := newTestContext()
			failure := svc.failoverOpenAIUpstreamHTTPError(c.Request.Context(), c, a, newJSONResponse(401, string(body)), body, openAIConcurrentRequestsMessage, "gpt-5.2")
			require.NotNil(t, failure)
			require.Equal(t, 503, failure.StatusCode)
			require.True(t, failure.RetryableOnSameAccount, "Chat/Messages already retry ordinary 503 on the same account")
			require.False(t, failure.RequestScopedTransient)
			require.False(t, failure.IsCredentialFailure())
		})
	}
}

func TestOpenAIConcurrentRequestsSmartWSHandshakeUsesOrdinary503Policy(t *testing.T) {
	for _, status := range []int{400, 401, 429, 503, 529} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c, _ := forcedWSContext(t, "/v1/responses", 1, "concurrency-handshake")
			a := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			svc := &OpenAIGatewayService{}
			body := []byte(concurrentRequestsWrappedFixture)
			failure := svc.smartWSRetryableRejection(c, a, status, nil, body, true, "gpt-5.2")
			require.NotNil(t, failure)
			require.Equal(t, 503, failure.StatusCode)
			require.True(t, failure.RetryableOnSameAccount)
			require.False(t, failure.RequestScopedTransient)
			require.False(t, failure.IsCredentialFailure())
		})
	}
}

func TestOpenAIConcurrentRequestsRiskDoesNotMatchWrapperAuthKeyword(t *testing.T) {
	risk, store, accounts, _, _ := riskHarness()
	r := store.state.Rules[7]
	r.Config.CustomErrorEnabled, r.Config.CustomErrorThreshold = true, 2
	r.Config.CustomErrorRules = []AccountRiskErrorMatch{{Keyword: "authentication"}}
	risk.counter429 = &risk429TestCounter{}
	gw := &OpenAIGatewayService{accountRisk: risk}
	a := &accounts.pool[0]
	ctx := context.Background()
	resp := newJSONResponse(401, concurrentRequestsWrappedFixture)
	gw.observeRiskHTTP(ctx, a, resp)
	_, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	gw.observeRiskHandshake(ctx, a, 401, []byte(concurrentRequestsWrappedFixture))
	gw.newAccountRiskModelObserver(ctx, nil, a, "gpt-5.2").ObserveOpenAI([]byte(concurrentRequestsWrappedFixture), "error")
	require.Empty(t, r.Events)
	require.Empty(t, store.stopped)
}

func TestOpenAIConcurrentRequestsDeliveredNativeFailureDoesNotRetry(t *testing.T) {
	c, _ := forcedWSContext(t, "/v1/responses", 1, "concurrency-delivered")
	a := &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	var delivered []byte
	err := writeSmartWSNativeFailure(c, a, 401, []byte(concurrentRequestsWrappedFixture), nil, func(payload []byte) error {
		delivered = append([]byte(nil), payload...)
		return nil
	})
	var failure *UpstreamFailoverError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, 503, failure.StatusCode)
	require.False(t, failure.ShouldRetryNextAccount())
	require.False(t, failure.RetryableOnSameAccount)
	require.True(t, SmartWSFailureDelivered(c))
	require.EqualValues(t, 503, gjson.GetBytes(delivered, "error.status_code").Int())
	require.NotContains(t, string(delivered), "authentication")
}
