//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
	"github.com/stretchr/testify/require"
)

func TestRefillIPv6RotationPreservesPolicyForOlderClients(t *testing.T) {
	s, store, _, _ := refillHarness(t)
	store.mutate(t, func(v *accountRefillState) {
		v.Config.Delivery.IPv6Rotation = &AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: 30, ProxyMode: "ovh_ipv6_next"}
	})
	ctx := context.Background()
	before, err := s.View(ctx)
	require.NoError(t, err)
	config := before.Config
	config.Delivery.IPv6Rotation = nil
	require.NoError(t, s.Configure(ctx, config, "", before.Revision))
	after, err := s.View(ctx)
	require.NoError(t, err)
	require.Equal(t, before.Config.Delivery.IPv6Rotation, after.Config.Delivery.IPv6Rotation)
	config = after.Config
	config.Delivery.IPv6Rotation = &AccountIPv6RotationConfig{Enabled: false, IntervalMinutes: 30, ProxyMode: "ovh_ipv6_next"}
	require.NoError(t, s.Configure(ctx, config, "", after.Revision))
	after, err = s.View(ctx)
	require.NoError(t, err)
	require.False(t, after.Config.Delivery.IPv6Rotation.Enabled)
}

type rotationWorkerFixture struct {
	accountRefillAccounts
	accountRefillAdmin
	accountIPv6RotationRepository
	mu      sync.Mutex
	called  []int64
	retried []int64
}

func (f *rotationWorkerFixture) ListDueAccountIPv6Rotations(context.Context, time.Time, int) ([]int64, error) {
	return []int64{1, 2}, nil
}
func (f *rotationWorkerFixture) RotateRefillAccountIPv6(ctx context.Context, id int64, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called = append(f.called, id)
	if id == 1 {
		return false, errors.New("allocation unavailable")
	}
	return true, nil
}
func (f *rotationWorkerFixture) DeferAccountIPv6Rotation(ctx context.Context, id int64, due, next time.Time, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !next.After(due) || message == "" {
		return errors.New("retry must have a future deadline and a safe error")
	}
	f.retried = append(f.retried, id)
	return nil
}

func TestAccountIPv6RotationWorkerContinuesWithoutPurchasingAndRetriesFailures(t *testing.T) {
	fixture := &rotationWorkerFixture{}
	// No provider or refill store: this worker cannot submit purchases or be
	// blocked by disabled purchasing/pushing or a slow supplier request.
	s := &AccountRefillService{accounts: fixture, admin: fixture}
	s.tickAccountIPv6Rotations(context.Background())
	require.ElementsMatch(t, []int64{1, 2}, fixture.called)
	require.Equal(t, []int64{1}, fixture.retried)
}

func TestRefillIPv6RotationValidationAndOrderSnapshot(t *testing.T) {
	c := refillTestConfig()
	require.NoError(t, c.Validate(), "legacy settings remain disabled")
	c.Delivery.IPv6Rotation = &AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: 20, ProxyMode: "ovh_ipv6_next"}
	require.NoError(t, c.Validate())
	for _, minutes := range []int{0, -1, 10081} {
		c.Delivery.IPv6Rotation.IntervalMinutes = minutes
		require.ErrorContains(t, c.Validate(), "切换间隔")
	}
	c.Delivery.IPv6Rotation.IntervalMinutes = 20
	c.Delivery.IPv6Rotation.ProxyMode = "random"
	require.ErrorContains(t, c.Validate(), "主池")
	c.Delivery.IPv6Rotation.Enabled = false
	require.NoError(t, c.Validate(), "disabled policy does not allocate")
	c.Delivery.IPv6Rotation.Enabled = true
	c.Delivery.IPv6Rotation.ProxyMode = "ovh_ipv6_same_pool"
	for _, initial := range []string{"direct", "random", "specified"} {
		c.Delivery.ProxyMode = initial
		require.Error(t, c.Validate(), "same-pool mode must require an initial managed IPv6")
	}
	for _, initial := range []string{"ovh_ipv6", "ovh_ipv6_backup", "ovh_ipv6_next"} {
		c.Delivery.ProxyMode = initial
		require.NoError(t, c.Validate())
	}

	for _, entry := range []string{"automatic", "manual", "daily"} {
		t.Run(entry, func(t *testing.T) {
			s, store, provider, _ := refillHarness(t)
			s.proxies = &refillIPv6Proxies{status: ovhipv6.Status{Configured: true, Available: true, Enabled: true}}
			store.mutate(t, func(v *accountRefillState) {
				v.Config.Delivery.ProxyMode = "ovh_ipv6_next"
				v.Config.Delivery.IPv6Rotation = &AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: 20, ProxyMode: "ovh_ipv6_same_pool"}
			})
			ctx := context.Background()
			switch entry {
			case "manual":
				request := manualRequest()
				request.Plan = "pro5x"
				require.NoError(t, s.Manual(ctx, request))
			case "daily":
				seedDailyRefill(t, store, time.Now().Truncate(time.Minute), 1)
			}
			require.NoError(t, s.run(ctx, false))
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Len(t, state.Jobs, 1)
			store.mutate(t, func(v *accountRefillState) {
				v.Config.Delivery.IPv6Rotation = &AccountIPv6RotationConfig{Enabled: false, IntervalMinutes: 60, ProxyMode: "ovh_ipv6"}
			})
			job := state.Jobs[0]
			delivery, err := provider.Delivery(ctx, "fixture", job.SupplierID)
			require.NoError(t, err)
			for _, supplier := range []string{"", refillProviderMuze, refillProvider558669} {
				job.Provider = supplier
				input, err := s.refillDeliveryInput(ctx, &job, delivery)
				require.NoError(t, err)
				require.Equal(t, &AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: 20, ProxyMode: "ovh_ipv6_same_pool"}, input.IPv6Rotation)
				historical, err := s.buildRefillDeliveryInput(ctx, &job, delivery, true)
				require.NoError(t, err)
				require.Nil(t, historical.IPv6Rotation, "expired reconciliation must not create a new timer")
			}
		})
	}
}

func TestAccountIPv6RotationEligibility(t *testing.T) {
	now := time.Now()
	future, past := now.Add(time.Hour), now.Add(-time.Second)
	base := Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, ExpiresAt: &future}
	require.True(t, accountIPv6RotationEligible(&base, now))
	for _, change := range []func(*Account){
		func(a *Account) { a.Status = "inactive" },
		func(a *Account) { a.Schedulable = false },
		func(a *Account) { a.Type = AccountTypeAPIKey },
		func(a *Account) { a.ExpiresAt = &past },
		func(a *Account) {
			a.Extra = map[string]any{AccountSourceExpiryExtraKey: past.Unix(), AccountSourceExpiryOriginExtraKey: "supplier_api"}
		},
	} {
		a := base
		change(&a)
		require.False(t, accountIPv6RotationEligible(&a, now))
	}
	require.False(t, accountIPv6RotationEligible(nil, now))
}
