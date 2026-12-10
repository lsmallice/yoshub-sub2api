package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type resetBudgetUpstream struct {
	accounts      []int64
	capacityFirst bool
}

func (u *resetBudgetUpstream) Do(_ *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.accounts = append(u.accounts, accountID)
	if u.capacityFirst && len(u.accounts) == 1 {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"error":{"type":"server_error","message":"temporary failure"}}`))}, nil
	}
	return nil, syscall.ECONNRESET
}

func (u *resetBudgetUpstream) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

// Exercise the actual HTTP handler and Forward together: a service-local retry
// would double these counts and bypass both explicit zero and the shared budget.
func TestOpenAIResponsesConnectionResetUsesSharedAccountBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name                string
		limit, wantAttempts int
		capacityFirst       bool
	}{
		{"disabled", 0, 1, false},
		{"one_retry", 1, 2, false},
		{"reset_cap", 5, 2, false},
		{"previous_retry_consumes_budget", 5, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(8933)
			accounts := []service.Account{{
				ID: 8933, Name: "reset-budget", Platform: service.PlatformOpenAI,
				Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
				Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.example.test",
					"pool_mode": true, "pool_mode_retry_status_codes": []any{float64(503)}},
				Extra: map[string]any{"openai_passthrough": false, "same_account_retry_count": tc.limit},
			}}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Default.RateMultiplier = 1
			cfg.Gateway.MaxAccountSwitches = 1
			accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
			upstream := &resetBudgetUpstream{capacityFirst: tc.capacityFirst}
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			gateway := service.NewOpenAIGatewayService(accountRepo, nil, nil, nil, nil, nil, nil,
				cfg, nil, nil, service.NewBillingService(cfg, nil), nil, billing, upstream,
				&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
			h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
				service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses",
				strings.NewReader(`{"model":"gpt-5.5","input":"hello","stream":true}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 1804, GroupID: &groupID,
				User:  &service.User{ID: 1704, Status: service.StatusActive},
				Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1704})
			h.Responses(c)
			require.Len(t, upstream.accounts, tc.wantAttempts)
			for _, id := range upstream.accounts {
				require.EqualValues(t, 8933, id)
			}
			require.Equal(t, http.StatusBadGateway, rec.Code)
		})
	}
}
