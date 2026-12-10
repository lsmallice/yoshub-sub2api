//go:build unit

package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefillEmergencyExcludesTriggerAccounts(t *testing.T) {
	for _, scenario := range []string{"expiring", "expired", "5h_low", "7d_low", "quota_floor", "forecast_disabled", "plan_floor", "cross_group_plan", "disabled", "healthy", "zero_floor", "stale_quota"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, store, _, accounts := refillHarness(t)
			now := time.Now()
			a := refillTestAccount(now.Add(2 * time.Hour))
			b := a
			b.ID, b.Concurrency = 2, 40
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 150}
			want := []int64{2}
			a.Extra = map[string]any{"codex_5h_used_percent": 85, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339)}
			switch scenario {
			case "expiring":
				a.Extra = map[string]any{AccountSourceExpiryExtraKey: now.Add(10 * time.Minute).Unix(), AccountSourceExpiryOriginExtraKey: "supplier_api"}
			case "expired":
				a.Extra = map[string]any{AccountSourceExpiryExtraKey: now.Add(-time.Minute).Unix(), AccountSourceExpiryOriginExtraKey: "supplier_api"}
			case "5h_low":
				a.Extra["codex_5h_used_percent"] = 90
			case "7d_low":
				a.Extra = map[string]any{"codex_7d_used_percent": 90, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339)}
			case "forecast_disabled":
				enabled := false
				state.Config.ForecastEnabled = &enabled
			case "plan_floor":
				a.Credentials = map[string]any{"plan_type": "pro20x"}
				a.Extra["codex_5h_used_percent"] = 80
				state.Config.PlanQuotaThresholds = map[string]AccountRefillQuotaThreshold{"pro20x": {MinRemaining5h: 20}}
			case "cross_group_plan":
				a.Extra["refill_job_id"], a.Extra["codex_5h_used_percent"] = "cross-group-delivery", 80
				state.Config.PlanQuotaThresholds = map[string]AccountRefillQuotaThreshold{"pro20x": {MinRemaining5h: 20}}
				other := &refillTestStore{}
				other.mutate(t, func(v *accountRefillState) {
					v.Config.GroupID = 3
					v.Jobs = []AccountRefillJob{{ID: "cross-group-delivery", AccountID: 1, Plan: "pro20x", Status: "imported", DeliveryGroupIDs: []int64{2, 3}}}
				})
				s.store = &refillGroupedTestStore{refillTestStore: store, children: map[int64]*refillTestStore{3: other}}
			case "disabled":
				a.Extra, a.Schedulable = nil, false
			case "healthy":
				a.Extra = nil
				want = []int64{1, 2}
			case "zero_floor":
				state.Config.MinRemaining5h = 0
				a.Extra["codex_5h_used_percent"] = 100
				want = []int64{1, 2}
			case "stale_quota":
				a.Extra["codex_5h_reset_at"] = now.Add(-time.Minute).Format(time.RFC3339)
				want = []int64{1, 2}
			}
			accounts.accounts = []Account{b, a}
			slots := NewConcurrencyService(&refillAdmissionTestCache{})
			s.loads = slots
			persist := func() error {
				return s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil })
			}
			require.NoError(t, s.enterRefillEmergency(ctx, &state))
			require.NoError(t, persist())
			require.Equal(t, []int64{1, 2}, state.Emergency.Members)
			require.Equal(t, want, state.Emergency.BoostedMembers)
			require.Equal(t, 150, slots.refillLimit(2, 2, 40))
			if len(want) == 1 {
				require.Equal(t, 60, slots.refillLimit(2, 1, 60))
			}
			require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
			require.Equal(t, want, state.Emergency.BoostedMembers, "unhealthy accounts stay excluded")
			// Renewal/reactivation is not delivery, but restores emergency eligibility.
			accounts.accounts[1] = refillTestAccount(now.Add(2 * time.Hour))
			require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
			require.NotNil(t, state.Emergency)
			require.Equal(t, []int64{1, 2}, state.Emergency.BoostedMembers)
			// A previously healthy account approaching depletion loses its boost.
			accounts.accounts[0].Extra = map[string]any{"codex_7d_used_percent": 99, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339)}
			require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
			require.Equal(t, 40, slots.refillLimit(2, 2, 40))
			accounts.accounts[1].Schedulable = false
			require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
			state, err = decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.NotNil(t, state.Emergency.BoostedMembers, "an empty target list must survive serialization")
			require.Empty(t, state.Emergency.BoostedMembers)
			restarted := NewConcurrencyService(&refillAdmissionTestCache{})
			(&AccountRefillService{loads: restarted}).publishRefillEmergency(&state)
			require.Equal(t, 40, restarted.refillLimit(2, 2, 40))
			accounts.accounts[1].Schedulable = true
			accounts.accounts[0].Extra = nil
			require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
			require.Equal(t, 150, slots.refillLimit(2, 2, 40), "healthy old accounts regain the boost")
			state, err = decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			(&AccountRefillService{loads: restarted}).publishRefillEmergency(&state)
			require.Equal(t, 150, restarted.refillLimit(2, 2, 40))
		})
	}
}

func TestRefillEmergencyRecoveredAccountKeepsNormalDemand(t *testing.T) {
	ctx := context.Background()
	s, store, _, accounts := refillHarness(t)
	a := refillTestAccount(time.Now().Add(2 * time.Hour))
	a.Concurrency = 100
	b := a
	b.ID = 2
	a.Schedulable = false
	accounts.accounts = []Account{a, b}
	cache := &refillAdmissionTestCache{inUse: 110}
	slots := NewConcurrencyService(cache)
	s.loads = slots
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 120}
	state.Config.TargetConcurrency = 80
	persist := func() error {
		return s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil })
	}
	require.NoError(t, s.enterRefillEmergency(ctx, &state))
	require.NoError(t, persist())
	require.Equal(t, []int64{2}, state.Emergency.BoostedMembers)
	accounts.accounts[0].Schedulable = true
	require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
	require.NotNil(t, state.Emergency, "recovering an existing account is not a delivery")
	require.Equal(t, []int64{1, 2}, state.Emergency.BoostedMembers)
	groupCtx := WithRefillSchedulingGroup(ctx, &state.Config.GroupID)
	admission, err := slots.AcquireAccountSlot(groupCtx, 1, 100)
	require.NoError(t, err)
	require.True(t, admission.Acquired, "the recovered account admits beyond 100 under the 120 override")
	admission.ReleaseFunc()
	for range 2 {
		require.NoError(t, s.enterRefillEmergency(ctx, &state))
		require.NoError(t, s.recoverRefillEmergency(ctx, &state, persist))
	}
	require.Equal(t, 120, slots.AccountSchedulingConcurrency(ctx, 2, &accounts.accounts[0]), "the override does not accumulate")
	loads := map[int64]*AccountLoadInfo{1: {CurrentConcurrency: 83}, 2: {CurrentConcurrency: 80}}
	e := evaluateAccountRefill(state.Config, accounts.accounts, loads, nil, time.Now())
	require.Equal(t, 200, e.Capacity)
	require.Equal(t, 200, e.ForecastCapacity)
	require.Equal(t, 163, e.InUse)
	require.True(t, refillCapacityHigh(state.Config, e), "81.5%% normal utilization must not become 67.9%% after emergency")
	require.Positive(t, e.Needed)
	require.Equal(t, 100, accounts.accounts[0].Concurrency)
}

func TestRefillOAuthLegacyTemporaryPauseRetainsCapacity(t *testing.T) {
	_, store, _, _ := refillHarness(t)
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	a := refillTestAccount(time.Now().Add(2 * time.Hour))
	a.Concurrency = 100
	until := time.Now().Add(time.Hour)
	a.TempUnschedulableUntil = &until
	e := evaluateAccountRefill(state.Config, []Account{a}, nil, nil, time.Now())
	require.Equal(t, 100, e.Capacity, "legacy OAuth temporary state cannot create false refill demand")
	a.Schedulable = false
	e = evaluateAccountRefill(state.Config, []Account{a}, nil, nil, time.Now())
	require.Zero(t, e.Capacity, "manual stop still excludes the account from refill capacity")
}

func TestRefillEmergencyNormalCapacityStillTriggersMoreOrders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		s, store, provider, accounts := failureRefillHarness(t)
		accounts.accounts = []Account{refillTestAccount(time.Now().Add(2 * time.Hour))}
		cache := &refillAdmissionTestCache{stubConcurrencyCacheForTest: stubConcurrencyCacheForTest{
			loadBatch: map[int64]*AccountLoadInfo{1: {CurrentConcurrency: 140}},
		}}
		slots := NewConcurrencyService(cache)
		s.loads = slots
		store.mutate(t, func(v *accountRefillState) {
			v.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 150}
			v.Config.MaxReady, v.Config.MaxInFlight, v.Config.ConcurrencySustainSeconds = 10, 3, 1
		})
		s.sampleCapacity(ctx)
		time.Sleep(time.Second)
		s.sampleCapacity(ctx)
		require.NoError(t, s.run(ctx, false))
		require.Len(t, provider.orders, 1)
		require.Equal(t, 150, slots.AccountSchedulingConcurrency(ctx, 2, &accounts.accounts[0]))
		require.Equal(t, 60, accounts.accounts[0].Concurrency)
		time.Sleep(time.Second)
		s.sampleCapacity(ctx)
		view, err := s.View(ctx)
		require.NoError(t, err)
		require.Equal(t, 60, view.Evaluation.Capacity)
		require.Equal(t, 60, view.Evaluation.ForecastCapacity)
		require.Equal(t, 60, view.Evaluation.PendingCapacity)
		require.Equal(t, 140, view.Evaluation.InUse)
		require.InDelta(t, 140.0/60*100, view.CapacityObservation.UtilizationPercent, 0.001)
		require.True(t, view.CapacityObservation.Ready)
		require.Positive(t, view.Evaluation.Needed, "150 emergency + 60 pending would incorrectly hide this gap")
		refillDue(t, store)
		require.NoError(t, s.run(ctx, false))
		require.Len(t, provider.orders, 2, "normal capacity must authorize another order during the boost")
		require.Equal(t, "并发利用率超过目标", provider.orders[1].Reason)
		// A successfully imported account restores normal limits without failure first.
		provider.states[provider.orders[0].ID] = "succeeded"
		for range 2 {
			refillDue(t, store)
			require.NoError(t, s.run(ctx, false))
		}
		state, err := decodeAccountRefillState(store.raw)
		require.NoError(t, err)
		require.Nil(t, state.Emergency)
		require.Equal(t, 60, slots.refillLimit(2, 1, 60))
		require.Len(t, provider.orders, 2)
	})
}

func TestRefillEmergencyOnlyStartsForReservedAutomaticWork(t *testing.T) {
	for _, scenario := range []string{"budget", "cooldown", "preview", "disabled", "manual", "save_failure", "daily"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			s, store, provider, accounts := failureRefillHarness(t)
			accounts.accounts = []Account{refillTestAccount(time.Now().Add(2 * time.Hour))}
			slots := NewConcurrencyService(&refillAdmissionTestCache{})
			s.loads = slots
			store.mutate(t, func(v *accountRefillState) {
				v.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 150}
				v.Config.MinReady, v.Config.MaxReady = 2, 3
				switch scenario {
				case "budget":
					v.Config.DailyMaxPoints = 1
				case "cooldown":
					v.LastSubmitAt = time.Now()
				case "disabled", "manual":
					v.Config.Enabled = false
				}
			})
			if scenario == "daily" {
				seedDailyRefill(t, store, time.Now().Truncate(time.Minute), 2)
			}
			if scenario == "manual" {
				require.NoError(t, s.Manual(ctx, manualRequest()))
			}
			store.failSave = scenario == "save_failure"
			err := s.run(ctx, scenario == "preview")
			if store.failSave {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			if scenario == "daily" {
				require.Len(t, state.Jobs, 2)
				require.NotNil(t, state.Emergency, "the batch activates before submission on the next tick")
				require.Equal(t, 150, slots.refillLimit(2, 1, 60))
			} else {
				require.Nil(t, state.Emergency)
				require.Equal(t, 60, slots.refillLimit(2, 1, 60))
			}
			if scenario != "manual" {
				require.Empty(t, provider.orders)
			}
		})
	}
}

func TestRefillEmergencyUpgradesLegacyTargetsBeforePublishing(t *testing.T) {
	ctx := context.Background()
	s, store, _, accounts := refillHarness(t)
	accounts.accounts = []Account{refillTestAccount(time.Now().Add(10 * time.Minute)), refillTestAccount(time.Now().Add(time.Hour))}
	accounts.accounts[1].ID = 2
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	state.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 150}
	state.Emergency = &refillEmergencyState{Since: time.Now(), Members: []int64{1, 2}}
	state.EmergencyGeneration = 1
	slots := NewConcurrencyService(&refillAdmissionTestCache{})
	s.loads = slots
	s.publishRefillEmergency(&state)
	require.Equal(t, 60, slots.refillLimit(2, 1, 60), "legacy targets wait for health classification")
	require.NoError(t, s.recoverRefillEmergency(ctx, &state, func() error {
		return s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil })
	}))
	require.Equal(t, 60, slots.refillLimit(2, 1, 60))
	require.Equal(t, 150, slots.refillLimit(2, 2, 60))
	require.Equal(t, []int64{2}, state.Emergency.BoostedMembers)
}

func TestRefillEmergencyStartsForMuze558669AndFallback(t *testing.T) {
	for _, route := range []string{"muze", "558669", "fallback"} {
		t.Run(route, func(t *testing.T) {
			var s *AccountRefillService
			var store *refillTestStore
			var accounts *refillTestAccounts
			var submitted func() int
			switch route {
			case "muze", "fallback":
				var provider *muzeTestProvider
				var admin *muzeTestAdmin
				if route == "fallback" {
					s, store, provider, admin = fallbackHarness(t)
				} else {
					s, store, provider, admin = muzeHarness(t)
				}
				accounts = admin.refillTestAccounts
				submitted = func() int { return provider.orders }
			case "558669":
				var provider *refill558669Fixture
				var admin *refill558669Accounts
				s, store, provider, admin = harness558669(t)
				accounts = admin.refillTestAccounts
				submitted = func() int { return len(provider.submitted) }
			}
			accounts.accounts = []Account{refillTestAccount(time.Now().Add(2 * time.Hour))}
			slots := NewConcurrencyService(&refillAdmissionTestCache{})
			s.loads = slots
			store.mutate(t, func(v *accountRefillState) {
				v.Config.EmergencyConcurrency = &RefillEmergencyConfig{Enabled: true, Limit: 150}
				v.Config.MinReady, v.Config.MaxReady = 2, 3
				v.Config.Enabled, v.Config.MonitorEnabled = true, true
				if route == "muze" {
					v.Config.PrimaryProvider, v.Config.Plan = refillProviderMuze, "pro20x"
				}
				if route == "fallback" {
					v.Config.MuzeFallback.FailureThreshold = 1
					v.Jobs = []AccountRefillJob{fallbackPrimaryJob("failed-primary", "failed", time.Now().Add(-time.Minute))}
				}
			})
			require.NoError(t, s.run(context.Background(), false))
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Equal(t, 1, submitted(), state.Message)
			require.NotNil(t, state.Emergency)
			require.Equal(t, []int64{1}, state.Emergency.BoostedMembers)
			require.Equal(t, 150, slots.refillLimit(2, 1, 60))
		})
	}
}
