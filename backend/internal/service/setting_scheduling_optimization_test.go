//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSchedulingOptimizationSettingsValidation(t *testing.T) {
	for _, mutate := range []func(*SchedulingOptimizationSettings){
		func(s *SchedulingOptimizationSettings) { s.MinConcurrency = 0 },
		func(s *SchedulingOptimizationSettings) { s.MinConcurrency = 1000001 },
		func(s *SchedulingOptimizationSettings) { s.Enabled = true; s.Rules = nil },
		func(s *SchedulingOptimizationSettings) { s.Rules = make([]SchedulingOptimizationRule, 101) },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].UsedPercent = 0 },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].UsedPercent = 101 },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].UsedPercent = math.NaN() },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].UsedPercent = math.Inf(1) },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].ReduceBy = 0 },
		func(s *SchedulingOptimizationSettings) { s.Rules[0].ReduceBy = 1000001 },
		func(s *SchedulingOptimizationSettings) { s.Rules[1].UsedPercent = 90 },
	} {
		settings := defaultSchedulingOptimization()
		mutate(&settings)
		_, err := normalizeSchedulingOptimization(settings)
		require.Error(t, err)
	}
	settings := defaultSchedulingOptimization()
	settings.Rules = []SchedulingOptimizationRule{{95, 20}, {80.5, 5}, {90, 10}}
	got, err := normalizeSchedulingOptimization(settings)
	require.NoError(t, err)
	require.Equal(t, []SchedulingOptimizationRule{{80.5, 5}, {90, 10}, {95, 20}}, got.Rules)
	require.Equal(t, 95.0, settings.Rules[0].UsedPercent, "normalization does not mutate caller")
}

func TestSchedulingOptimizationConcurrentReadsAndSaves(t *testing.T) {
	s := enabledOptimizationSettings(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if worker == 0 {
					settings := defaultSchedulingOptimization()
					settings.Enabled = i%2 == 0
					if _, err := s.SetSchedulingOptimization(ctx, settings); err != nil {
						t.Error(err)
					}
				} else if worker%2 == 0 {
					settings, err := s.GetSchedulingOptimization(ctx)
					if err != nil {
						t.Error(err)
					}
					settings.Rules[0].ReduceBy = 99 // Must not mutate shared runtime data.
				} else {
					if s.schedulingOptimization(ctx).Rules[0].ReduceBy != 10 {
						t.Error("caller mutated runtime rules")
					}
				}
			}
		}()
	}
	wg.Wait()
}

func TestSchedulingOptimizationSettingsPersistenceReplicaAndFailure(t *testing.T) {
	ctx := context.Background()
	repo := &panelRateLimitSettingRepo{}
	first, replica := NewSettingService(repo, nil), NewSettingService(repo, nil)
	require.False(t, first.schedulingOptimization(ctx).Enabled)
	require.False(t, replica.schedulingOptimization(ctx).Enabled)
	settings := defaultSchedulingOptimization()
	settings.Enabled = true
	saved, err := first.SetSchedulingOptimization(ctx, settings)
	require.NoError(t, err)
	saved.Rules[0].ReduceBy = 900
	require.Equal(t, 10, first.schedulingOptimization(ctx).Rules[0].ReduceBy, "callers cannot mutate cache")
	for range 100 {
		require.True(t, first.schedulingOptimization(ctx).Enabled)
	}
	require.Equal(t, 2, repo.getValueCalls, "hot paths do not query settings DB")
	replica.schedulingOptimizationCache.Store(&cachedSchedulingOptimization{settings: defaultSchedulingOptimization(), expiresAt: time.Now().Add(-time.Second)})
	require.True(t, replica.schedulingOptimization(ctx).Enabled)
	require.True(t, NewSettingService(repo, nil).schedulingOptimization(ctx).Enabled, "restart preserves configuration")
	repo.getValueErr = errors.New("unavailable")
	first.schedulingOptimizationCache.Store(&cachedSchedulingOptimization{settings: settings, expiresAt: time.Now().Add(-time.Second)})
	require.True(t, first.schedulingOptimization(ctx).Enabled, "temporary errors keep last successful rules")
	_, err = first.GetSchedulingOptimization(ctx)
	require.Error(t, err, "admin must see read failure")
	first.settingRepo = &astraPriorityWriteFailureRepo{repo}
	settings.Enabled = false
	_, err = first.SetSchedulingOptimization(ctx, settings)
	require.Error(t, err)
	require.True(t, first.schedulingOptimization(ctx).Enabled, "failed saves must not affect live rules")
}
