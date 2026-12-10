//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type uniqueRefillFendudu struct{ *fenduduTestProvider }

func (p uniqueRefillFendudu) Order(ctx context.Context, token string, j AccountRefillJob) (*fenduduOrder, error) {
	order, err := p.fenduduTestProvider.Order(ctx, token, j)
	p.cycle.ID = "rvc_" + j.ID
	order.CycleIDs = []string{p.cycle.ID}
	return order, err
}

type uniqueRefillMuze struct{ *muzeTestProvider }

func (p uniqueRefillMuze) Order(ctx context.Context, token string, j AccountRefillJob) (*muzeOrder, error) {
	order, err := p.muzeTestProvider.Order(ctx, token, j)
	p.cycle.ID = "rvc_" + j.ID
	order.ID = p.cycle.ID
	return order, err
}

func TestRefillFailedMixedThreePlusOneContinuesWithBackupEnabled(t *testing.T) {
	ctx := context.Background()
	s, store, muze, wallet, accounts := reverseRefillHarness(t)
	fendudu := &fenduduTestProvider{t: t, store: store, products: []FenduduProduct{{Product: "promax", AvailableNow: 20}}}
	s.fendudu, s.muze = uniqueRefillFendudu{fendudu}, uniqueRefillMuze{muze}
	muze.products = []MuzeProduct{{Product: "pro50xv2", Plan: "pro50x", Mode: "studio", Remaining: 20, Stock: 20, AvailableNow: 20}}
	store.mutate(t, func(v *accountRefillState) {
		v.Config.PrimaryProvider = refillProviderFendudu
		v.Config.RotationEnabled = true
		v.Config.Rotation = []AccountRefillRotationStep{{Provider: refillProviderFendudu, Plan: "promax", Count: 3}, {Provider: refillProviderMuze, Plan: "pro50xv2", Count: 1}}
		v.Config.MuzeFallback.Provider = refillProviderMuze
		v.Config.MuzeFallback.Plan = "pro50xv2"
		v.Config.MinReady, v.Config.MaxReady, v.Config.MaxInFlight = 1, 1, 1
		v.Config.CooldownSeconds = 3600
		v.Config.PlanImportConcurrency = map[string]int{"promax": 123, "pro50xv2": 94}
		v.Fendudu = fenduduRefillState{EncryptedToken: "cipher", TokenHash: "wallet", ConnectionID: "s2e_fixture"}
	})
	previous := ""
	for i := range 9 {
		if i > 0 {
			store.mutate(t, func(v *accountRefillState) {
				v.NextCheckAt = time.Now().Add(time.Hour)
				v.Jobs[0].NextAttemptAt = time.Time{}
				if v.Jobs[0].Provider == refillProviderFendudu {
					fendudu.cycle.Status = "order_stopped"
				} else {
					muze.cycle.Status = "failed"
				}
			})
		}
		require.NoError(t, s.run(ctx, false))
		v, err := decodeAccountRefillState(store.raw)
		require.NoError(t, err)
		require.Len(t, v.Jobs, i+1, v.Message)
		job := v.Jobs[0]
		if i%4 == 3 {
			require.Equal(t, refillProviderMuze, job.Provider)
			require.Equal(t, "pro50xv2", job.MuzeProductID)
			require.Equal(t, 94, job.Concurrency)
		} else {
			require.Equal(t, refillProviderFendudu, job.Provider)
			require.Equal(t, "promax", job.Plan)
			require.Equal(t, 123, job.Concurrency)
		}
		require.Equal(t, (i+1)%4, v.RotationCursor)
		require.False(t, job.isBackup(), "confirmed failures cannot be intercepted by the backup rule")
		require.Equal(t, previous, job.ReplacesJobID)
		if i > 0 {
			require.Equal(t, v.Jobs[1].Provider == refillProviderFendudu, v.Jobs[1].BudgetReleased, "a Muze failure without a refund receipt must not pretend to release prepaid quota")
			require.Equal(t, job.ID, v.Jobs[1].ReplacementJobID)
		}
		previous = job.ID
		// Restore only durable state, then repeat ticks while the new order is pending.
		s = &AccountRefillService{store: store, provider: wallet, muze: s.muze, fendudu: s.fendudu, encryptor: s.encryptor, accounts: s.accounts, admin: accounts, groups: s.groups, loads: s.loads}
		for range 3 {
			require.NoError(t, s.run(ctx, false))
		}
		require.Equal(t, i+1, fendudu.orders+muze.orders)
	}
	require.Empty(t, wallet.orders)
}

func TestRefillBackupPlanUsedForFailureTimeoutAndShortage(t *testing.T) {
	for _, provider := range []string{refillProviderMuze, refillProviderFendudu} {
		for _, trigger := range []string{"failure", "timeout", "shortage"} {
			t.Run(provider+"/"+trigger, func(t *testing.T) {
				s, store, muze, wallet, _ := reverseRefillHarness(t)
				fendudu := &fenduduTestProvider{t: t, store: store, products: []FenduduProduct{{Product: "promax", AvailableNow: 20}}}
				s.fendudu = fendudu
				muze.products = []MuzeProduct{{Product: "pro50xv2", Plan: "pro50x", Mode: "studio", Remaining: 20, Stock: 20, AvailableNow: 20}}
				plan := "pro50xv2"
				if provider == refillProviderFendudu {
					plan = "promax"
				}
				store.mutate(t, func(v *accountRefillState) {
					v.Config.PrimaryProvider = "1208"
					v.Config.MuzeFallback.Provider, v.Config.MuzeFallback.Plan = provider, plan
					v.Config.PlanImportConcurrency[plan] = 91
					v.Fendudu = fenduduRefillState{EncryptedToken: "cipher", TokenHash: "wallet", ConnectionID: "s2e_fixture"}
					if trigger != "shortage" {
						status := "failed"
						if trigger == "timeout" {
							status = "processing"
						}
						v.Jobs = []AccountRefillJob{fallbackPrimaryJob("source", status, time.Now().Add(-6*time.Minute))}
					}
				})
				if trigger == "shortage" {
					wallet.available = 0
				}
				require.NoError(t, s.run(context.Background(), false))
				v, err := decodeAccountRefillState(store.raw)
				require.NoError(t, err)
				require.NotEmpty(t, v.Jobs)
				job := v.Jobs[0]
				require.True(t, job.isBackup(), v.Message)
				require.Equal(t, provider, job.Provider)
				require.Equal(t, 91, job.Concurrency)
				if provider == refillProviderMuze {
					require.Equal(t, plan, job.MuzeProductID)
					require.True(t, job.MuzeStudio)
				} else {
					require.Equal(t, plan, job.Plan)
				}
				require.Equal(t, 1, muze.orders+fendudu.orders)
				require.Empty(t, wallet.orders)
			})
		}
	}
}

func TestRefillBackupPlanPersistsAcrossLegacySaveAndValidatesSupplier(t *testing.T) {
	ctx := context.Background()
	s, _, _, _, _ := reverseRefillHarness(t)
	v, err := s.View(ctx)
	require.NoError(t, err)
	require.Equal(t, "pro20x", v.Config.backupPlan(), "legacy rules retain their original default")
	c := v.Config
	c.PrimaryProvider = "1208"
	c.MuzeFallback.Provider, c.MuzeFallback.Plan = refillProviderMuze, "pro50xv2"
	require.NoError(t, s.Configure(ctx, c, "", v.Revision))
	v, err = s.View(ctx)
	require.NoError(t, err)
	c = v.Config
	c.MuzeFallback.Plan = ""
	c.CooldownSeconds++
	require.NoError(t, s.Configure(ctx, c, "", v.Revision))
	v, err = s.View(ctx)
	require.NoError(t, err)
	require.Equal(t, "pro50xv2", v.Config.MuzeFallback.Plan)
	c = v.Config
	c.MuzeFallback.Provider = "1208"
	require.ErrorContains(t, c.Validate(), "主号商与备用号商不能相同")
	c.MuzeFallback.Provider = refillProvider558669
	require.ErrorContains(t, c.Validate(), "备用套餐")
	c.MuzeFallback.Provider = ""
	c.RotationEnabled = true
	c.Rotation = mixedRefillSteps()
	require.NoError(t, c.Validate(), "1208 accepts opaque catalog IDs; availability is checked before purchasing")
	c.MuzeFallback.Provider = refillProviderMuze
	require.NoError(t, c.Validate())
}

func TestRefillManualAndDailyFailureNeverScheduleReplacement(t *testing.T) {
	for _, kind := range []string{"manual", "daily"} {
		t.Run(kind, func(t *testing.T) {
			s, store, muze, wallet, _ := reverseRefillHarness(t)
			store.mutate(t, func(v *accountRefillState) {
				v.Config.PrimaryProvider = "1208"
				v.Config.RotationEnabled = true
				v.Config.Rotation = mixedRefillSteps()
				v.Config.Mode = "interval"
				v.NextIntervalAt = time.Now().Add(time.Hour)
				job := fallbackPrimaryJob("source", "processing", time.Now())
				job.NextAttemptAt = time.Time{}
				if kind == "manual" {
					job.ManualRequestID, job.Reason = "manual", "手动补号"
				} else {
					job.DailyBatchID = "daily"
				}
				v.Jobs = []AccountRefillJob{job}
			})
			wallet.states["supplier-source"] = "failed"
			for range 3 {
				refillDue(t, store)
				require.NoError(t, s.run(context.Background(), false))
			}
			v, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Equal(t, "failed", v.Jobs[0].Status)
			require.False(t, v.Jobs[0].ReplacementPending)
			require.Empty(t, v.Jobs[0].ReplacementJobID)
			require.Empty(t, v.Jobs[0].MuzeFallbackJobID)
			require.Zero(t, v.RotationCursor)
			require.Zero(t, v.IntervalRemaining)
			require.Empty(t, wallet.orders)
			require.Zero(t, muze.orders)
			// Also verify the non-rotation backup path excludes these failures.
			store.mutate(t, func(v *accountRefillState) { v.Config.RotationEnabled = false })
			require.NoError(t, s.run(context.Background(), false))
			require.Empty(t, wallet.orders)
			require.Zero(t, muze.orders)
		})
	}
}

func TestRefillFailureAndTimeoutUseCurrentConfiguredSKU(t *testing.T) {
	c := refillTestConfig()
	c.PrimaryProvider, c.Plan = refillProviderFendudu, "promax"
	state := accountRefillState{Config: c, Jobs: []AccountRefillJob{fallbackPrimaryJob("old", "failed", time.Now().Add(-time.Hour))}}
	require.Equal(t, refillRoute{refillProviderFendudu, "promax"}, nextRefillPurchaseRoute(&state))
	state.Jobs[0].Status = "processing"
	state.Jobs[0].Provider, state.Jobs[0].Plan = refillProviderFendudu, "promax"
	state.Config.PrimaryProvider, state.Config.Plan = refillProviderMuze, "pro50xv2"
	applyRefillTimeoutRetry(&state, state.Jobs, time.Now())
	require.Equal(t, "old", state.Evaluation.TimeoutRetryJobID)
	require.Equal(t, refillProviderMuze, state.Evaluation.TimeoutRetryProvider)
	require.Equal(t, "pro50xv2", state.Evaluation.TimeoutRetryPlan)
}
