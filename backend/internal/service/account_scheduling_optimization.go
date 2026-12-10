package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type schedulingOptimizationAccountReader interface {
	GetAccount(context.Context, int64) (*Account, error)
}

type AccountSchedulingOptimization struct {
	BaseConcurrency      int      `json:"base_concurrency"`
	EffectiveConcurrency int      `json:"effective_concurrency"`
	UsedPercent          *float64 `json:"used_percent"`
	Reduction            int      `json:"reduction"`
	MatchedRules         int      `json:"matched_rules"`
}

// Only actual provider seven-day quota windows qualify. Lifetime spending,
// five-hour limits, elapsed windows and unknown quota are not substitutes.
func accountSevenDayQuota(a *Account, now time.Time) *accountSchedulingThresholdCandidate {
	if a == nil {
		return nil
	}
	var candidate *accountSchedulingThresholdCandidate
	switch {
	case a.IsOpenAIOAuth() && a.QuotaDimension != "spark":
		if _, ok := schedulingQuotaNumber(a.Extra["codex_7d_used_percent"]); ok && openAICodexSnapshotIdentityTrusted(a) {
			candidate = openAIThresholdCandidate(a.Extra, "7d", now)
		}
	case a.Platform == PlatformAnthropic && (a.Type == AccountTypeOAuth || a.Type == AccountTypeSetupToken):
		if utilization, ok := schedulingQuotaNumber(a.Extra["passive_usage_7d_utilization"]); ok && utilization >= 0 && utilization <= 1 {
			candidate = &accountSchedulingThresholdCandidate{
				usedPercent: utilization * 100,
				until:       parseSchedulingResetAt(a.Extra["passive_usage_7d_reset"]),
			}
		}
	}
	if candidate == nil || candidate.until == nil || !candidate.until.After(now) ||
		math.IsNaN(candidate.usedPercent) || math.IsInf(candidate.usedPercent, 0) || candidate.usedPercent < 0 || candidate.usedPercent > 100 {
		return nil
	}
	return candidate
}

func schedulingQuotaNumber(raw any) (float64, bool) {
	switch raw.(type) {
	case float64, float32, int, int64, json.Number, string:
		value, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64)
		return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
	default:
		return 0, false
	}
}

// Recalculate from the unmodified limit, never from an earlier derived limit.
// All matched rows deduct once. A floor cannot raise an already smaller cap,
// and finite concurrency can never become zero (which means unlimited).
func evaluateSchedulingOptimization(settings SchedulingOptimizationSettings, a *Account, normal int, now time.Time) AccountSchedulingOptimization {
	result := AccountSchedulingOptimization{BaseConcurrency: normal, EffectiveConcurrency: normal}
	if !settings.Enabled || normal <= 0 {
		return result
	}
	quota := accountSevenDayQuota(a, now)
	if quota == nil {
		return result
	}
	result.UsedPercent = &quota.usedPercent
	floor := min(normal, max(1, settings.MinConcurrency))
	for _, rule := range settings.Rules {
		if quota.usedPercent >= rule.UsedPercent {
			result.MatchedRules++
			result.EffectiveConcurrency -= min(max(0, rule.ReduceBy), result.EffectiveConcurrency-floor)
		}
	}
	result.Reduction = normal - result.EffectiveConcurrency
	return result
}

// Called once during wiring, before request handling starts.
func (s *ConcurrencyService) SetSchedulingOptimization(settings *SettingService, accounts schedulingOptimizationAccountReader) {
	s.optimizationSettings, s.optimizationAccounts = settings, accounts
}

func (s *ConcurrencyService) SchedulingOptimization(ctx context.Context, groupID int64, a *Account) *AccountSchedulingOptimization {
	if s == nil || a == nil {
		return nil
	}
	settings := s.optimizationSettings.schedulingOptimization(ctx)
	if !settings.Enabled {
		return nil
	}
	normal := s.refillAccountLimit(groupID, a)
	result := evaluateSchedulingOptimization(settings, a, normal, time.Now())
	return &result
}

func (s *ConcurrencyService) AccountSchedulingConcurrency(ctx context.Context, groupID int64, a *Account) int {
	if a == nil {
		return 0
	}
	if result := s.SchedulingOptimization(ctx, groupID, a); result != nil {
		return result.EffectiveConcurrency
	}
	return s.refillAccountLimit(groupID, a)
}

func (s *ConcurrencyService) AccountSchedulingLoadFactor(ctx context.Context, groupID int64, a *Account) int {
	if a == nil {
		return 1
	}
	normal := a.EffectiveLoadFactor()
	if !accountRiskConcurrencyProtected(a) {
		normal = s.refillLimit(groupID, a.ID, normal)
	}
	if a.LoadFactor != nil && *a.LoadFactor > 0 {
		normal = *a.LoadFactor
	}
	if result := s.SchedulingOptimization(ctx, groupID, a); result != nil && result.Reduction > 0 {
		return min(normal, result.EffectiveConcurrency)
	}
	return normal
}

// Enforce at the common slot gate, including waits, same-account retries and
// subsequent native WS turns. Snapshot reads coalesce for concurrent callers;
// no account DB writes, new quota probes or connection resets are performed.
func (s *ConcurrencyService) optimizedSlotLimit(ctx context.Context, accountID int64, requested int) (int, error) {
	groupID := refillSchedulingGroup(ctx)
	normal := s.refillLimit(groupID, accountID, requested)
	settings := s.optimizationSettings.schedulingOptimization(ctx)
	if !settings.Enabled && s.optimizationAccounts == nil {
		return normal, nil
	}
	if s.optimizationAccounts == nil {
		return 0, fmt.Errorf("scheduling optimization account reader is unavailable")
	}
	value, err, _ := s.optimizationAccountGroup.Do(strconv.FormatInt(accountID, 10), func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		return s.optimizationAccounts.GetAccount(readCtx, accountID)
	})
	if err != nil {
		return 0, fmt.Errorf("read account for scheduling optimization: %w", err)
	}
	a, _ := value.(*Account)
	if a == nil {
		return 0, fmt.Errorf("account %d is unavailable for scheduling optimization", accountID)
	}
	// Respect a concurrent 429/admin reduction, including a previously unlimited
	// caller. Keep an explicit narrower caller cap as well.
	fresh := s.refillAccountLimit(groupID, a)
	if fresh > 0 && (normal <= 0 || fresh < normal) {
		normal = fresh
	}
	return evaluateSchedulingOptimization(settings, a, normal, time.Now()).EffectiveConcurrency, nil
}
