//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRefillTimeoutMixedRotationContinuesAcrossRestart(t *testing.T) {
	for _, backup := range []bool{false, true} {
		for _, ready := range []int{0, 1} {
			t.Run(fmt.Sprintf("backup=%t/ready=%d", backup, ready), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx := context.Background()
					s, store, muze, wallet, accounts := reverseRefillHarness(t)
					if ready > 0 {
						accounts.accounts = []Account{refillTestAccount(time.Now().Add(3 * time.Hour))}
					}
					store.mutate(t, func(v *accountRefillState) {
						minutes := 2
						v.Config.PrimaryProvider = "1208"
						v.Config.RotationEnabled = true
						v.Config.Rotation = []AccountRefillRotationStep{
							{Provider: "1208", Plan: "pro20x", Count: 1},
							{Provider: refillProviderMuze, Plan: "pro20x", Count: 3},
						}
						v.Config.MinReady, v.Config.MaxReady, v.Config.MaxInFlight = ready+1, ready+1, 1
						v.Config.CooldownSeconds = 5
						v.Config.TimeoutRetryMinutes = &minutes
						v.Config.MuzeFallback.Enabled = backup
						v.Config.MuzeFallback.TimeoutMinutes = 1
					})
					previousID := ""
					for i, want := range []string{"1208", "muze", "muze", "muze", "1208"} {
						if i > 0 {
							// Even an earlier backup deadline must not replace a rotation step.
							time.Sleep(time.Minute)
							require.NoError(t, s.run(ctx, false))
							time.Sleep(time.Minute - time.Nanosecond)
							require.NoError(t, s.run(ctx, false))
							before, err := decodeAccountRefillState(store.raw)
							require.NoError(t, err)
							require.Len(t, before.Jobs, i, "no new order before its timeout")
							time.Sleep(time.Nanosecond)
						}
						require.NoError(t, s.run(ctx, false))
						v, err := decodeAccountRefillState(store.raw)
						require.NoError(t, err)
						require.Len(t, v.Jobs, i+1, v.Message)
						job := v.Jobs[0]
						require.Equal(t, want, refillPublicProvider(job.Provider))
						require.Equal(t, (i+1)%4, v.RotationCursor)
						require.Equal(t, "pro20x", job.Plan)
						require.False(t, job.isBackup(), "timeouts use the next rotation slot")
						if i > 0 && ready == 0 {
							require.Equal(t, previousID, job.TimeoutRetryOf)
							require.Contains(t, job.ReasonDetail, "轮转")
						} else {
							require.Empty(t, job.TimeoutRetryOf)
						}
						for _, old := range v.Jobs[1:] {
							require.True(t, old.pending(), "old orders remain available for reconciliation")
							require.False(t, old.BudgetReleased)
						}
						usage := v.Usage[job.CreatedAt.In(refillTimezone).Format("2006-01-02")]
						require.Equal(t, i+1, usage.Count)
						previousID = job.ID
						// Keep the fake suppliers pending, then restore only durable state.
						store.mutate(t, func(v *accountRefillState) {
							for j := range v.Jobs {
								v.Jobs[j].NextAttemptAt = time.Now().Add(24 * time.Hour)
							}
						})
						s = &AccountRefillService{store: store, provider: wallet, muze: muze, encryptor: s.encryptor,
							accounts: s.accounts, admin: accounts, groups: s.groups, loads: s.loads}
						for range 3 {
							require.NoError(t, s.run(ctx, false))
						}
						after, err := decodeAccountRefillState(store.raw)
						require.NoError(t, err)
						require.Len(t, after.Jobs, i+1)
						require.Equal(t, v.RotationCursor, after.RotationCursor)
					}
					require.Len(t, wallet.orders, 2)
					require.Equal(t, 3, muze.orders)
				})
			})
		}
	}
}

func TestRefillTimeoutWithoutRotationUsesCurrentPlan(t *testing.T) {
	s, store, p, _ := failureRefillHarness(t)
	seedStalledRefill(t, store, "review", time.Now().Add(-20*time.Minute))
	store.mutate(t, func(v *accountRefillState) {
		v.Config.RotationEnabled = false
		v.Config.Plan = "pro5x"
	})
	require.NoError(t, s.run(context.Background(), false))
	require.Len(t, p.orders, 1)
	require.Equal(t, "pro5x", p.orders[0].Plan)
	require.Empty(t, p.orders[0].Provider)
	v, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Equal(t, 1, v.RotationCursor)
}

func TestRefillTimeoutRotationReservationFailureKeepsStep(t *testing.T) {
	s, store, p, _ := failureRefillHarness(t)
	seedStalledRefill(t, store, "review", time.Now().Add(-20*time.Minute))
	p.afterCatalog = func() { store.failSave = true }
	require.Error(t, s.run(context.Background(), false))
	require.Empty(t, p.orders)
	v, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Len(t, v.Jobs, 1)
	require.Equal(t, 1, v.RotationCursor)
	store.failSave, p.afterCatalog = false, nil
	require.NoError(t, s.run(context.Background(), false))
	require.Len(t, p.orders, 1)
	require.Equal(t, "pro5x", p.orders[0].Plan)
	v, err = decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Zero(t, v.RotationCursor)
}
