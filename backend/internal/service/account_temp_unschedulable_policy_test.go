//go:build unit

package service

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOAuthNoTempPauseRequestPaths(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformAntigravity, PlatformGrok} {
		t.Run(platform, func(t *testing.T) {
			repo := &rateLimitAccountRepoStub{}
			blocker := &runtimeBlockRecorder{}
			limiter := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			limiter.SetAccountRuntimeBlocker(blocker)
			account := &Account{ID: 414, Type: AccountTypeOAuth, Platform: platform, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"refresh_token": "fixture", "temp_unschedulable_enabled": true,
					"temp_unschedulable_rules": []any{map[string]any{"error_code": 503, "keywords": []any{"overloaded"}, "duration_minutes": 30}}}}
			require.False(t, limiter.HandleTempUnschedulable(context.Background(), account, 503, []byte(`{"error":{"message":"overloaded"}}`), "gpt-5.1"))
			require.False(t, limiter.triggerStreamTimeoutTempUnsched(context.Background(), account, &StreamTimeoutSettings{TempUnschedMinutes: 10}, "gpt-5.1"))
			tempUnscheduleAccountForTransportError(context.Background(), repo, account, "proxy unavailable")
			gateway := &OpenAIGatewayService{accountRepo: repo}
			gateway.tempUnscheduleOpenAITransportError(context.Background(), account, "proxy unavailable", time.Minute)
			require.False(t, gateway.isOpenAIAccountRuntimeBlocked(account))
			require.Zero(t, repo.tempCalls)
			require.Zero(t, repo.setErrorCalls)
			require.Empty(t, blocker.accounts)
		})
	}
}

func TestOAuthNoTempPauseWrappedConcurrency401(t *testing.T) {
	repo := &rateLimitAccountRepoStub{}
	blocker := &runtimeBlockRecorder{}
	limiter := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	limiter.SetAccountRuntimeBlocker(blocker)
	account := &Account{ID: 414, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"refresh_token": "fixture"}}
	body := []byte(`{"error":{"type":"authentication_error","message":"authentication failed (status=503): {\"error\":\"Too many concurrent requests\"}"}}`)
	require.False(t, limiter.HandleUpstreamError(context.Background(), account, http.StatusUnauthorized, nil, body))
	require.Zero(t, repo.tempCalls)
	require.Zero(t, repo.setErrorCalls)
	require.Empty(t, blocker.accounts)
}

func TestOAuthNoTempPauseKeepsIndependentSchedulingLimits(t *testing.T) {
	future := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		name   string
		change func(*Account)
	}{
		{"manual_stop", func(a *Account) { a.Schedulable = false }},
		{"credential_error", func(a *Account) { a.Status = StatusError }},
		{"quota_window", func(a *Account) { a.RateLimitResetAt = &future }},
		{"lease_expired", func(a *Account) { past := time.Now().Add(-time.Hour); a.ExpiresAt = &past; a.AutoPauseOnExpired = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{Type: AccountTypeOAuth, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, TempUnschedulableUntil: &future}
			require.True(t, account.IsSchedulable(), "old temporary state must not block OAuth")
			tc.change(account)
			require.False(t, account.IsSchedulable())
		})
	}
	api := &Account{Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, TempUnschedulableUntil: &future}
	require.False(t, api.IsSchedulable(), "API-key temporary pauses retain their policy")
}

func TestOAuthNoTempPauseIgnoresOnlyLegacyModelRule(t *testing.T) {
	future := time.Now().Add(time.Hour)
	limit := map[string]any{"rate_limit_reset_at": future.Format(time.RFC3339),
		"reason": fmt.Sprintf(`{"scope":"model","rule_index":0,"until_unix":%d}`, future.Unix())}
	a := &Account{Type: AccountTypeOAuth, Platform: PlatformOpenAI,
		Extra: map[string]any{"model_rate_limits": map[string]any{"gpt-5.1": limit}}}
	require.Zero(t, a.GetModelRateLimitRemainingTime("gpt-5.1"))
	limit["reason"] = "openai_codex_spark_rate_limit"
	require.Positive(t, a.GetModelRateLimitRemainingTime("gpt-5.1"), "provider quota limits must remain active")
}
