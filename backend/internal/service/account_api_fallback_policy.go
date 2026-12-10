package service

import (
	"context"
	"log/slog"
	"time"
)

// The configured role, not the activation lease, grants exemption. A backup
// must remain protected in standby and in every group sharing that account.
func riskAPIFallbackID(state *AccountRiskState, accountID int64) bool {
	if state == nil || accountID <= 0 {
		return false
	}
	for _, r := range state.Rules {
		if r != nil && r.Config.Enabled && r.Config.APIFallback != nil &&
			r.Config.APIFallback.Enabled && r.Config.APIFallback.AccountID == accountID {
			return true
		}
	}
	return false
}

// IsAccountRiskAPIFallback identifies the configured API backup in every group,
// including standby. Repositories use the same role when applying automation.
func IsAccountRiskAPIFallback(state *AccountRiskState, a *Account) bool {
	// Request snapshots can predate a new group binding. The current configured
	// account ID must win over stale membership carried by an in-flight request.
	return riskAPIAccount(a) && riskAPIFallbackID(state, a.ID)
}

func readAPIFallbackPolicy(ctx context.Context, store AccountRiskStore) (*AccountRiskState, error) {
	if store == nil {
		return nil, nil
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if reader, ok := store.(interface {
		ReadAPIFallbackPolicy(context.Context) (*AccountRiskState, error)
	}); ok {
		return reader.ReadAPIFallbackPolicy(read)
	}
	return store.Read(read)
}

// Only API-key error/automation paths read this policy; successful business
// traffic and OAuth requests do not add a settings lookup. If the policy cannot
// be read, defer automatic mutations instead of potentially disabling a backup.
func apiFallbackAutomationExempt(ctx context.Context, store AccountRiskStore, a *Account) bool {
	if !riskAPIAccount(a) || store == nil {
		return false
	}
	state, err := readAPIFallbackPolicy(ctx, store)
	if err != nil {
		slog.Warn("api_fallback_policy_unavailable", "account_id", a.ID, "error", err)
		return true
	}
	return IsAccountRiskAPIFallback(state, a)
}

func (s *RateLimitService) apiFallbackExempt(ctx context.Context, a *Account) bool {
	return s != nil && apiFallbackAutomationExempt(ctx, s.accountRiskStore, a)
}

func (s *OpenAIGatewayService) apiFallbackExempt(ctx context.Context, a *Account) bool {
	if s == nil {
		return false
	}
	if s.accountRisk != nil {
		return apiFallbackAutomationExempt(ctx, s.accountRisk.store, a)
	}
	return s.rateLimitService.apiFallbackExempt(ctx, a)
}
