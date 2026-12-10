//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func optimizationTestAccount(used float64) *Account {
	return &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 100,
		Status: StatusActive, Schedulable: true, Extra: map[string]any{
			"codex_7d_used_percent": used, "codex_7d_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339),
			"codex_usage_updated_at": time.Now().Format(time.RFC3339),
		}}
}

func enabledOptimizationSettings(t *testing.T) *SettingService {
	t.Helper()
	s := NewSettingService(&panelRateLimitSettingRepo{}, nil)
	settings := defaultSchedulingOptimization()
	settings.Enabled = true
	_, err := s.SetSchedulingOptimization(context.Background(), settings)
	require.NoError(t, err)
	return s
}

func TestSchedulingOptimizationCumulativeThresholdsAndRecovery(t *testing.T) {
	settings := defaultSchedulingOptimization()
	settings.Enabled = true
	a := optimizationTestAccount(0)
	for _, step := range []struct {
		used           float64
		limit, matches int
	}{
		{89.99, 100, 0}, {90, 90, 1}, {94.99, 90, 1}, {95, 70, 2},
		{95, 70, 2}, {100, 70, 2}, {50, 100, 0}, {95, 70, 2}, {0, 100, 0},
	} {
		a.Extra["codex_7d_used_percent"] = step.used
		got := evaluateSchedulingOptimization(settings, a, a.Concurrency, time.Now())
		require.Equal(t, step.limit, got.EffectiveConcurrency, "used=%v", step.used)
		require.Equal(t, step.matches, got.MatchedRules)
		require.Equal(t, 100, a.Concurrency, "never persist or repeatedly subtract derived limits")
	}
	settings.Rules = append(settings.Rules, SchedulingOptimizationRule{80, 5})
	a.Extra["codex_7d_used_percent"] = 95.0
	require.Equal(t, 65, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency)
	settings.Enabled = false
	require.Equal(t, 100, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency)
}

func TestSchedulingOptimizationMinimumAndUnknownUsage(t *testing.T) {
	settings := defaultSchedulingOptimization()
	settings.Enabled, settings.MinConcurrency = true, 5
	for _, tc := range []struct{ base, expected int }{{20, 5}, {2, 2}, {0, 0}, {-1, -1}} {
		got := evaluateSchedulingOptimization(settings, optimizationTestAccount(99), tc.base, time.Now())
		require.Equal(t, tc.expected, got.EffectiveConcurrency)
	}
	for name, mutate := range map[string]func(*Account){
		"missing":       func(a *Account) { delete(a.Extra, "codex_7d_used_percent") },
		"null":          func(a *Account) { a.Extra["codex_7d_used_percent"] = nil },
		"malformed":     func(a *Account) { a.Extra["codex_7d_used_percent"] = "unknown" },
		"negative":      func(a *Account) { a.Extra["codex_7d_used_percent"] = -1.0 },
		"out_of_range":  func(a *Account) { a.Extra["codex_7d_used_percent"] = 101.0 },
		"nan":           func(a *Account) { a.Extra["codex_7d_used_percent"] = math.NaN() },
		"no_reset":      func(a *Account) { delete(a.Extra, "codex_7d_reset_at") },
		"elapsed_reset": func(a *Account) { a.Extra["codex_7d_reset_at"] = time.Now().Add(-time.Second).Format(time.RFC3339) },
		"different_identity": func(a *Account) {
			a.Credentials = map[string]any{"email": "a@example.com"}
			a.Extra["email"] = "b@example.com"
		},
		"spark":          func(a *Account) { a.QuotaDimension = "spark" },
		"api_key":        func(a *Account) { a.Type = AccountTypeAPIKey },
		"other_platform": func(a *Account) { a.Platform = PlatformGemini },
	} {
		t.Run(name, func(t *testing.T) {
			a := optimizationTestAccount(95)
			mutate(a)
			got := evaluateSchedulingOptimization(settings, a, 100, time.Now())
			require.Equal(t, 100, got.EffectiveConcurrency)
			require.Nil(t, got.UsedPercent)
		})
	}
}

func TestSchedulingOptimizationUsesProviderWindowUnits(t *testing.T) {
	settings := defaultSchedulingOptimization()
	settings.Enabled = true
	for _, kind := range []string{AccountTypeOAuth, AccountTypeSetupToken} {
		for _, used := range []any{0.95, "0.95", 1} {
			a := &Account{Platform: PlatformAnthropic, Type: kind, Extra: map[string]any{
				"passive_usage_7d_utilization": used, "passive_usage_7d_reset": time.Now().Add(time.Hour).Unix(),
			}}
			require.Equal(t, 70, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency)
			a.Extra["passive_usage_7d_reset"] = time.Now().Add(-time.Second).Unix()
			require.Equal(t, 100, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency)
		}
	}
	a := optimizationTestAccount(95)
	delete(a.Extra, "codex_7d_reset_at")
	a.Extra["codex_7d_reset_after_seconds"] = 3600
	require.Equal(t, 70, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency, "relative reset anchored to snapshot")
	a.Extra["codex_usage_updated_at"] = time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	require.Equal(t, 100, evaluateSchedulingOptimization(settings, a, 100, time.Now()).EffectiveConcurrency)
}

type optimizationAccountReader struct {
	accounts map[int64]*Account
	err      error
}

func (r *optimizationAccountReader) GetAccount(_ context.Context, id int64) (*Account, error) {
	return r.accounts[id], r.err
}

type optimizationConcurrencyCache struct {
	schedulerTestConcurrencyCache
	used   map[int64]int
	limits map[int64]int
	loads  map[int64]int
}

func (c *optimizationConcurrencyCache) AcquireAccountSlot(_ context.Context, id int64, limit int, _ string) (bool, error) {
	c.limits[id] = limit
	if c.used[id] >= limit {
		return false, nil
	}
	c.used[id]++
	return true, nil
}
func (c *optimizationConcurrencyCache) ReleaseAccountSlot(_ context.Context, id int64, _ string) error {
	c.used[id]--
	return nil
}
func (c *optimizationConcurrencyCache) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	out := map[int64]*AccountLoadInfo{}
	for _, a := range accounts {
		c.loads[a.ID] = a.MaxConcurrency
		out[a.ID] = &AccountLoadInfo{AccountID: a.ID, CurrentConcurrency: c.used[a.ID], LoadRate: c.used[a.ID] * 100 / max(1, a.MaxConcurrency)}
	}
	return out, nil
}
func newOptimizationConcurrencyCache() *optimizationConcurrencyCache {
	return &optimizationConcurrencyCache{used: map[int64]int{}, limits: map[int64]int{}, loads: map[int64]int{}}
}

func TestSchedulingOptimizationSlotGateRechecksLimitsAndKeepsInFlight(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(95)
	reader := &optimizationAccountReader{accounts: map[int64]*Account{a.ID: a}}
	cache := newOptimizationConcurrencyCache()
	cache.used[a.ID] = 69
	svc := NewConcurrencyService(cache)
	svc.SetSchedulingOptimization(enabledOptimizationSettings(t), reader)
	first, err := svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.NoError(t, err)
	require.True(t, first.Acquired)
	second, err := svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.NoError(t, err)
	require.False(t, second.Acquired)
	require.Equal(t, 70, cache.limits[a.ID])
	// A native WS turn or wait retries with its originally captured 100. The
	// gate must use the new 429/admin limit rather than that stale input.
	a.Concurrency = 80
	third, err := svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.NoError(t, err)
	require.False(t, third.Acquired)
	require.Equal(t, 50, cache.limits[a.ID])
	require.Equal(t, 70, cache.used[a.ID])
	first.ReleaseFunc()
	require.Equal(t, 69, cache.used[a.ID])
	a.Extra["codex_7d_used_percent"] = 10.0
	recovered, err := svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.NoError(t, err)
	require.True(t, recovered.Acquired)
	require.Equal(t, 80, cache.limits[a.ID])
	recovered.ReleaseFunc()
	reader.err = errors.New("unavailable")
	_, err = svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.Error(t, err)
	settings, err := svc.optimizationSettings.GetSchedulingOptimization(ctx)
	require.NoError(t, err)
	settings.Enabled = false
	_, err = svc.optimizationSettings.SetSchedulingOptimization(ctx, settings)
	require.NoError(t, err)
	// Even with quota optimization disabled the fresh 429/admin cap is required.
	_, err = svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.Error(t, err)
	reader.err = nil
	disabled, err := svc.AcquireAccountSlot(ctx, a.ID, 100)
	require.NoError(t, err)
	require.True(t, disabled.Acquired)
	require.Equal(t, 80, cache.limits[a.ID])
	disabled.ReleaseFunc()
}

func TestSchedulingOptimizationPreservesLoadFactorAndEmergencyRules(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(95)
	svc := NewConcurrencyService(newOptimizationConcurrencyCache())
	svc.SetSchedulingOptimization(enabledOptimizationSettings(t), &optimizationAccountReader{accounts: map[int64]*Account{1: a}})
	svc.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 80, members: []int64{1}})
	group := int64(7)
	ctx = WithRefillSchedulingGroup(ctx, &group)
	got, err := svc.optimizedSlotLimit(ctx, 1, 100)
	require.NoError(t, err)
	require.Equal(t, 50, got)
	require.Equal(t, 50, svc.AccountSchedulingConcurrency(ctx, 7, a))
	require.Equal(t, 50, svc.AccountSchedulingLoadFactor(ctx, 7, a))
	load := 20
	a.LoadFactor = &load
	require.Equal(t, 20, svc.AccountSchedulingLoadFactor(ctx, 7, a), "preserve narrower custom weighting")
	load = 200
	require.Equal(t, 50, svc.AccountSchedulingLoadFactor(ctx, 7, a), "do not understate load at reduced capacity")
}

func TestSchedulingOptimizationActualSelectionAcrossSchedulerModes(t *testing.T) {
	for _, advanced := range []bool{false, true} {
		for _, weighted := range []bool{false, true} {
			for _, model := range []string{"gpt-6-astra", "gpt-5.1"} {
				t.Run(fmt.Sprintf("advanced=%v/weighted=%v/model=%s", advanced, weighted, model), func(t *testing.T) {
					accounts := astraPriorityTestAccounts()
					for i := range accounts {
						accounts[i].Type = AccountTypeOAuth
						accounts[i].Concurrency = 100
						accounts[i].Extra = optimizationTestAccount(0).Extra
					}
					accounts[0].Extra["codex_7d_used_percent"] = 95.0
					// Isolate reduction from the separate, existing quota stop threshold.
					accounts[0].Extra["auto_pause_7d_threshold"] = 1.0
					svc := newAstraPriorityTestService(accounts, advanced, weighted, true, schedulerTestConcurrencyCache{})
					cache := newOptimizationConcurrencyCache()
					cache.used[accounts[0].ID] = 70
					svc.concurrencyService = NewConcurrencyService(cache)
					svc.concurrencyService.SetSchedulingOptimization(enabledOptimizationSettings(t), &optimizationAccountReader{accounts: map[int64]*Account{accounts[0].ID: &accounts[0], accounts[1].ID: &accounts[1]}})
					selected, _ := selectAstraPriorityTestAccount(t, svc, model, "", false, nil)
					require.Equal(t, accounts[1].ID, selected.Account.ID, "full after optimization, even though original limit was 100")
					require.True(t, selected.Acquired)
					if model == "gpt-5.1" {
						require.NotEmpty(t, cache.loads, "ordinary scheduling must use adjusted loads")
					}
					if len(cache.loads) > 0 {
						require.Equal(t, 70, cache.loads[accounts[0].ID])
					}
				})
			}
		}
	}
}

func TestSchedulingOptimizationGroupCapacityUsesSameLimits(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(95)
	accounts := &groupCapacityAccountRepoStub{rows: []GroupAccountCapacityRow{
		{GroupID: 7, AccountID: 1, Platform: a.Platform, Type: a.Type, Concurrency: 100, Extra: a.Extra},
		{GroupID: 7, AccountID: 2, Platform: a.Platform, Type: a.Type, Concurrency: 100, Extra: a.Extra, Credentials: map[string]any{"email": "different@example.com"}},
	}}
	a.Extra["email"] = "valid@example.com"
	concurrency := NewConcurrencyService(&groupCapacityConcurrencyCacheStub{counts: map[int64]int{1: 75, 2: 20}})
	concurrency.SetSchedulingOptimization(enabledOptimizationSettings(t), nil)
	svc := NewGroupCapacityService(accounts, &groupCapacityGroupRepoStub{groupIDs: []int64{7}}, concurrency, nil, nil)
	got, err := svc.GetAllGroupCapacity(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, 170, got[0].ConcurrencyMax)
	require.Equal(t, 95, got[0].ConcurrencyUsed, "in-flight usage is never rewritten")
}
