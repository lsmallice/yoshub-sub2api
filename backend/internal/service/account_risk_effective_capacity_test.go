//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type riskEffectiveCapacityLoads struct {
	*riskTestLoads
	limits *ConcurrencyService
}

func (l *riskEffectiveCapacityLoads) AccountSchedulingConcurrency(ctx context.Context, group int64, a *Account) int {
	return l.limits.AccountSchedulingConcurrency(ctx, group, a)
}

func TestRiskCapacityUsesEmergencyAdmissionLimit(t *testing.T) {
	s, store, _, loads, now := riskHarness()
	slots := NewConcurrencyService(newOptimizationConcurrencyCache())
	slots.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 120, members: []int64{1, 2}})
	s.loads = &riskEffectiveCapacityLoads{loads, slots}
	for second := 0; second <= 10; second++ {
		_, err := s.tick(context.Background(), now.Add(time.Duration(second)*time.Second))
		require.NoError(t, err)
	}
	require.Empty(t, store.stopped, "90/120 is only 75%%, not evidence of a full later account")
	check := store.state.Rules[7].Observation.CapacityChecks[2]
	require.Equal(t, 120, check.Target.Capacity)
	require.Equal(t, 75.0, check.Target.Percent)
	loads.second = 108
	for second := 11; second <= 21; second++ {
		_, err := s.tick(context.Background(), now.Add(time.Duration(second)*time.Second))
		require.NoError(t, err)
	}
	require.Equal(t, []int64{1}, store.stopped, "108/120 reaches the real 90%% threshold")
}

func TestRiskCapacityUsesSevenDayLimitAndInvalidatesOldEvidence(t *testing.T) {
	s, store, accounts, loads, now := riskHarness()
	for i := range accounts.pool {
		accounts.pool[i].Extra = optimizationTestAccount(95).Extra
	}
	loads.first, loads.second = 40, 63
	slots := NewConcurrencyService(newOptimizationConcurrencyCache())
	slots.SetSchedulingOptimization(enabledOptimizationSettings(t), nil)
	s.loads = &riskEffectiveCapacityLoads{loads, slots}
	c := &store.state.Rules[7].Config
	c.CapacityNotifyOnly = true
	var job *accountRiskJob
	for second := 0; second <= 10; second++ {
		var err error
		job, err = riskSingleTick(t, s, context.Background(), now.Add(time.Duration(second)*time.Second))
		require.NoError(t, err)
	}
	require.NotNil(t, job)
	require.Equal(t, 70, store.state.Rules[7].Observation.CapacityChecks[2].Target.Capacity)
	_, err := s.probeAccount(context.Background(), job, now.Add(11*time.Second))
	require.NoError(t, err)
	accounts.pool[1].Extra = optimizationTestAccount(0).Extra
	_, err = s.probeAccount(context.Background(), job, now.Add(11*time.Second))
	require.ErrorContains(t, err, "capacity pair changed", "old evidence cannot act after effective capacity changes")
	_, err = s.tick(context.Background(), now.Add(11*time.Second))
	require.NoError(t, err)
	require.Nil(t, store.state.Rules[7].Observation.CapacityChecks[1].AnomalySince)
}

func TestRefillEmergencyCannotOverrideRiskReduction(t *testing.T) {
	s, store, accounts, _, now := riskHarness()
	c := &store.state.Rules[7].Config
	c.RateLimit429ReduceConcurrency, c.RateLimit429ConcurrencyLimit, c.RateLimit429Threshold = true, 1, 1
	s.counter429 = &risk429TestCounter{}
	cache := newOptimizationConcurrencyCache()
	slots := NewConcurrencyService(cache)
	slots.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 120, members: []int64{1}})
	for _, token := range []string{"one", "two"} {
		_, err := s.Handle429(context.Background(), &accounts.pool[0], token, now)
		require.NoError(t, err)
	}
	a := &accounts.pool[0]
	slots.SetSchedulingOptimization(nil, &optimizationAccountReader{accounts: map[int64]*Account{a.ID: a}})
	require.Equal(t, 1, a.Concurrency)
	require.Equal(t, 1, slots.AccountSchedulingConcurrency(context.Background(), 7, a))
	require.Equal(t, 1, slots.SchedulingCapacity(context.Background(), 7, a).EffectiveConcurrency)
	require.Empty(t, slots.SchedulingCapacity(context.Background(), 7, a).EmergencyGroups)
	cache.used[a.ID] = 2
	group := int64(7)
	result, err := slots.AcquireAccountSlot(WithRefillSchedulingGroup(context.Background(), &group), a.ID, 100)
	require.NoError(t, err)
	require.False(t, result.Acquired, "stale wait/native WS limit must not restore emergency capacity")
	require.Equal(t, 2, cache.used[a.ID], "accepted requests are not cancelled")
	require.Equal(t, 1, cache.limits[a.ID])
	slots.refillEmergency.Store(int64(7), &refillEmergencyLimits{})
	result, err = slots.AcquireAccountSlot(WithRefillSchedulingGroup(context.Background(), &group), a.ID, 100)
	require.NoError(t, err)
	require.False(t, result.Acquired, "exiting emergency must not undo a cap on a waiting request")
	require.Equal(t, 1, cache.limits[a.ID])
	slots.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 120, members: []int64{1}})
	config := refillTestConfig()
	config.GroupID = 7
	state := &accountRefillState{Config: config, Emergency: &refillEmergencyState{Members: []int64{1}}}
	require.Empty(t, refillEmergencyHealthyMembers(state, accounts.pool, nil, now), "protection also survives a new emergency")
	a.Concurrency = 100
	require.Equal(t, 120, slots.AccountSchedulingConcurrency(context.Background(), 7, a), "explicit restoration releases the protection")
}

func TestRefillEmergencyRespectsManualReductionAcrossRestart(t *testing.T) {
	s, store, _, accounts := refillHarness(t)
	a := refillTestAccount(time.Now().Add(time.Hour))
	a.Concurrency = 100
	accounts.accounts = []Account{a}
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 120}
	slots := NewConcurrencyService(newOptimizationConcurrencyCache())
	s.loads = slots
	require.NoError(t, s.enterRefillEmergency(context.Background(), &state))
	persist := func() error {
		return s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil })
	}
	require.NoError(t, persist())
	accounts.accounts[0].Concurrency = 40
	require.Equal(t, 40, slots.AccountSchedulingConcurrency(context.Background(), 2, &accounts.accounts[0]), "protect immediately, before refill tick")
	require.NoError(t, s.recoverRefillEmergency(context.Background(), &state, persist))
	require.Empty(t, state.Emergency.BoostedMembers)
	reloaded, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	restarted := NewConcurrencyService(newOptimizationConcurrencyCache())
	(&AccountRefillService{loads: restarted}).publishRefillEmergency(&reloaded)
	require.Equal(t, 40, restarted.AccountSchedulingConcurrency(context.Background(), 2, &accounts.accounts[0]))
	accounts.accounts[0].Concurrency = 100
	require.NoError(t, s.recoverRefillEmergency(context.Background(), &state, persist))
	require.Equal(t, 120, slots.AccountSchedulingConcurrency(context.Background(), 2, &accounts.accounts[0]))
}
