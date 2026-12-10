//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchedulingCapacityShowsEmergencyWithoutOptimization(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(95)
	a.GroupIDs = []int64{7, 2, 7}
	svc := NewConcurrencyService(newOptimizationConcurrencyCache())
	svc.refillEmergency.Store(int64(2), &refillEmergencyLimits{limit: 120, members: []int64{1}})
	svc.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 150, members: []int64{1}})
	svc.refillEmergency.Store(int64(99), &refillEmergencyLimits{limit: 500, members: []int64{1}})
	for _, tc := range []struct {
		group  int64
		limit  int
		groups []AccountEmergencyGroupCapacity
	}{
		{0, 150, []AccountEmergencyGroupCapacity{{2, 120, 120}, {7, 150, 150}}},
		{2, 120, []AccountEmergencyGroupCapacity{{2, 120, 120}}},
		{7, 150, []AccountEmergencyGroupCapacity{{7, 150, 150}}},
		{99, 100, nil},
	} {
		got := svc.SchedulingCapacity(ctx, tc.group, a)
		require.Equal(t, 100, got.NormalConcurrency)
		require.Equal(t, tc.limit, got.EffectiveConcurrency)
		require.Equal(t, tc.groups, got.EmergencyGroups)
		require.Nil(t, got.Optimization)
	}
	require.Equal(t, []int64{7, 2, 7}, a.GroupIDs, "display must not mutate cached account membership")
	svc.refillEmergency.Store(int64(2), &refillEmergencyLimits{})
	svc.refillEmergency.Store(int64(7), &refillEmergencyLimits{limit: 150, members: []int64{9}})
	got := svc.SchedulingCapacity(ctx, 0, a)
	require.Equal(t, 100, got.EffectiveConcurrency)
	require.Empty(t, got.EmergencyGroups)
}

func TestSchedulingCapacityMatchesOptimizedAdmission(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(95)
	a.GroupIDs = []int64{2, 7}
	svc := NewConcurrencyService(newOptimizationConcurrencyCache())
	svc.SetSchedulingOptimization(enabledOptimizationSettings(t), &optimizationAccountReader{accounts: map[int64]*Account{1: a}})
	svc.refillEmergency.Store(int64(2), &refillEmergencyLimits{limit: 120, members: []int64{1}})
	for _, group := range []int64{0, 2, 7} {
		got := svc.SchedulingCapacity(ctx, group, a)
		expectedGroup := group
		if group == 0 {
			expectedGroup = 2
		}
		require.Equal(t, svc.AccountSchedulingConcurrency(ctx, expectedGroup, a), got.EffectiveConcurrency)
		require.Equal(t, 70, got.NormalConcurrency)
		require.Equal(t, 30, got.Optimization.Reduction)
		require.Equal(t, got.EffectiveConcurrency, got.Optimization.EffectiveConcurrency)
		if group == 7 {
			require.Empty(t, got.EmergencyGroups)
		} else {
			require.Equal(t, []AccountEmergencyGroupCapacity{{2, 120, 90}}, got.EmergencyGroups)
		}
	}
	require.Equal(t, 100, a.Concurrency)
}

func TestSchedulingCapacityHandlesLowerAndUnlimitedLimits(t *testing.T) {
	ctx := context.Background()
	a := optimizationTestAccount(0)
	svc := NewConcurrencyService(newOptimizationConcurrencyCache())
	svc.refillEmergency.Store(int64(2), &refillEmergencyLimits{limit: 80, members: []int64{1}})
	a.GroupIDs = []int64{2}
	require.Equal(t, 80, svc.SchedulingCapacity(ctx, 0, a).EffectiveConcurrency)
	a.GroupIDs = []int64{2, 3}
	require.Equal(t, 100, svc.SchedulingCapacity(ctx, 0, a).EffectiveConcurrency)
	a.Concurrency = 0
	require.Zero(t, svc.SchedulingCapacity(ctx, 0, a).EffectiveConcurrency)
	require.Equal(t, 80, svc.SchedulingCapacity(ctx, 2, a).EffectiveConcurrency)
	a.GroupIDs = nil
	require.Empty(t, svc.SchedulingCapacity(ctx, 0, a).EmergencyGroups)
	var unavailable *ConcurrencyService
	require.Nil(t, unavailable.SchedulingCapacity(ctx, 0, a))
}
