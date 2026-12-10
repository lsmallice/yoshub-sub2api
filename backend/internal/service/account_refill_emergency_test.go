//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type refillAdmissionTestCache struct {
	stubConcurrencyCacheForTest
	inUse int
}

func (c *refillAdmissionTestCache) AcquireAccountSlot(_ context.Context, _ int64, limit int, _ string) (bool, error) {
	if c.inUse >= limit {
		return false, nil
	}
	c.inUse++
	return true, nil
}

func (c *refillAdmissionTestCache) ReleaseAccountSlot(context.Context, int64, string) error {
	c.inUse--
	return nil
}

func TestRefillEmergencyAdmissionAndRecovery(t *testing.T) {
	ctx := context.Background()
	s, store, _, accounts := refillHarness(t)
	a := refillTestAccount(time.Now().Add(time.Hour))
	a.Concurrency, a.GroupIDs = 30, []int64{2, 3}
	b := a
	b.ID, b.Concurrency = 2, 60
	accounts.accounts = []Account{b, a}
	cache := &refillAdmissionTestCache{inUse: 44}
	slots := NewConcurrencyService(cache)
	s.loads = slots
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 80}
	storeState := func(raw string) error { store.raw = raw; return nil }
	persist := func() error { return s.saveRefillRuntime(&state, storeState) }
	require.NoError(t, s.enterRefillEmergency(ctx, &state))
	require.Error(t, s.saveRefillRuntime(&state, func(string) error { return errors.New("storage offline") }))
	require.Equal(t, 30, slots.refillLimit(2, 1, 30))
	require.NoError(t, persist())
	require.Equal(t, 80, slots.refillLimit(2, 2, 60))
	require.Equal(t, 30, slots.refillLimit(3, 1, 30))
	require.Equal(t, int64(1), state.EmergencyGeneration)
	require.NoError(t, s.enterRefillEmergency(ctx, &state))
	require.Equal(t, int64(1), state.EmergencyGeneration)
	emergency, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	otherInstance := NewConcurrencyService(cache)
	(&AccountRefillService{loads: otherInstance}).publishRefillEmergency(&emergency)
	require.Equal(t, 80, otherInstance.refillLimit(2, 1, 30))
	require.Equal(t, 90, evaluateAccountRefill(state.Config, accounts.accounts, nil, nil, time.Now()).Capacity)
	groupCtx := WithRefillSchedulingGroup(ctx, &state.Config.GroupID)
	active, err := slots.AcquireAccountSlot(groupCtx, 1, 30)
	require.NoError(t, err)
	require.True(t, active.Acquired)
	require.Equal(t, 45, cache.inUse)

	accounts.accounts[1].Concurrency = 40
	newAccount := a
	newAccount.ID, newAccount.Schedulable = 3, false
	accounts.accounts = append(accounts.accounts, newAccount)
	require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
	require.NotNil(t, state.Emergency)
	accounts.accounts[2].Schedulable, accounts.accounts[2].GroupIDs = true, []int64{3}
	require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
	require.NotNil(t, state.Emergency)
	accounts.accounts[2].GroupIDs = []int64{2}
	require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
	require.Nil(t, state.Emergency)
	s.publishRefillEmergency(&emergency) // An older sample finishing late.
	require.Equal(t, 40, slots.refillLimit(2, 1, 40))
	require.Equal(t, 60, slots.refillLimit(2, 2, 60))
	require.Equal(t, 45, cache.inUse)
	blocked, err := slots.AcquireAccountSlot(groupCtx, 1, 40)
	require.NoError(t, err)
	require.False(t, blocked.Acquired)
	active.ReleaseFunc()
	require.Equal(t, 44, cache.inUse)
}

func TestRefillEmergencyTriggersAndDisable(t *testing.T) {
	ctx := context.Background()
	s, store, _, accounts := refillHarness(t)
	accounts.accounts = []Account{refillTestAccount(time.Now().Add(time.Hour))}
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.NoError(t, s.checkRefillStock(ctx, &state, refillStockUnavailable("out of stock")))
	require.Nil(t, state.Emergency)
	state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 20}
	for _, cause := range []error{nil, context.DeadlineExceeded, supplyUnavailable("no credit"), invalidManualRefill("local hold")} {
		require.NoError(t, s.checkRefillStock(ctx, &state, cause))
		require.Nil(t, state.Emergency)
	}
	require.NoError(t, s.confirmRefillFailure(ctx, &state, &AccountRefillJob{GroupID: 2, ManualRequestID: "manual"}))
	require.Nil(t, state.Emergency)
	require.NoError(t, s.checkRefillStock(ctx, &state, refillStockUnavailable("out of stock")))
	require.NotNil(t, state.Emergency)
	s.loads = NewConcurrencyService(&refillAdmissionTestCache{})
	require.NoError(t, s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil }))
	oldForm := state.Config
	oldForm.EmergencyConcurrency = nil
	require.NoError(t, s.Configure(ctx, oldForm, "", state.Revision))
	state, err = decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Equal(t, 20, state.Config.EmergencyConcurrency.Limit)
	changed := state.Config
	changed.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 75}
	require.NoError(t, s.Configure(ctx, changed, "", state.Revision))
	slots := s.loads.(*ConcurrencyService)
	require.Equal(t, 75, slots.refillLimit(2, 1, 60))
	changed.EmergencyConcurrency.Enabled = false
	require.NoError(t, s.Configure(ctx, changed, "", state.Revision+1))
	require.Equal(t, 60, slots.refillLimit(2, 1, 60))
	require.NoError(t, s.run(ctx, false))
	state, err = decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Nil(t, state.Emergency)
}

func TestRefillEmergencyWorkerKeepsBuyingUntilImport(t *testing.T) {
	ctx := context.Background()
	s, store, supplier, accounts := failureRefillHarness(t)
	a := refillTestAccount(time.Now().Add(10 * time.Minute))
	b := refillTestAccount(time.Now().Add(time.Hour))
	b.ID, b.Concurrency = 2, 40
	accounts.accounts = []Account{a, b}
	slots := NewConcurrencyService(&refillAdmissionTestCache{})
	s.loads = slots
	store.mutate(t, func(s *accountRefillState) {
		s.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 80}
		s.Config.MinReady, s.Config.MaxReady = 2, 2
	})
	supplier.beforeSubmit = func(AccountRefillJob) {
		state, err := decodeAccountRefillState(store.raw)
		require.NoError(t, err)
		require.NotNil(t, state.Emergency, "activation must be durable before the supplier request")
		require.Equal(t, []int64{1, 2}, state.Emergency.Members)
		require.Equal(t, []int64{2}, state.Emergency.BoostedMembers)
		require.Equal(t, 60, slots.refillLimit(2, 1, 60), "the expiring trigger account keeps its normal limit")
		require.Equal(t, 80, slots.refillLimit(2, 2, 40))
	}
	require.NoError(t, s.run(ctx, false))
	require.Len(t, supplier.orders, 1)
	first := supplier.orders[0].ID
	supplier.statusErr = context.DeadlineExceeded
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	read := func() accountRefillState {
		state, err := decodeAccountRefillState(store.raw)
		require.NoError(t, err)
		return state
	}
	require.NotNil(t, read().Emergency, "queuing and lookup timeouts keep the temporary limit active")
	supplier.statusErr, supplier.states[first] = nil, "failed"
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.NotNil(t, read().Emergency)
	require.Len(t, supplier.orders, 2)
	supplier.states[supplier.orders[1].ID] = "succeeded"
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.NotNil(t, read().Emergency, "a supplier success alone is not a usable account")
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.Nil(t, read().Emergency)
	require.Len(t, accounts.accounts, 3)
	require.Equal(t, 60, slots.refillLimit(2, 1, 60))
	require.Equal(t, 40, slots.refillLimit(2, 2, 40))
}
