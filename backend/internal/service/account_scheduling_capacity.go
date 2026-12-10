package service

import (
	"context"
	"slices"
	"time"
)

type AccountEmergencyGroupCapacity struct {
	GroupID              int64 `json:"group_id"`
	Concurrency          int   `json:"concurrency"`
	EffectiveConcurrency int   `json:"effective_concurrency"`
}

type AccountSchedulingCapacity struct {
	NormalConcurrency    int                             `json:"normal_concurrency"`
	EffectiveConcurrency int                             `json:"effective_concurrency"`
	EmergencyGroups      []AccountEmergencyGroupCapacity `json:"emergency_groups,omitempty"`
	Optimization         *AccountSchedulingOptimization  `json:"-"`
}

// Administrative display only. Refill demand must continue using the saved
// account concurrency, not these temporary admission limits. In the unfiltered
// list show the highest admission limit across the account's bound groups and
// identify each emergency override separately; limits are never added together.
func (s *ConcurrencyService) SchedulingCapacity(ctx context.Context, groupID int64, a *Account) *AccountSchedulingCapacity {
	if s == nil || a == nil {
		return nil
	}
	settings := s.optimizationSettings.schedulingOptimization(ctx)
	now := time.Now()
	normal := evaluateSchedulingOptimization(settings, a, a.Concurrency, now)
	selected := normal
	result := &AccountSchedulingCapacity{NormalConcurrency: normal.EffectiveConcurrency}
	groups := slices.Clone(a.GroupIDs)
	if groupID > 0 {
		groups = nil
		if slices.Contains(a.GroupIDs, groupID) {
			groups = []int64{groupID}
		}
	}
	slices.Sort(groups)
	groups = slices.Compact(groups)
	picked := false
	for _, id := range groups {
		if id <= 0 {
			continue
		}
		current := normal
		if limit, active := s.refillEmergencyLimit(id, a.ID); active && !accountRiskConcurrencyProtected(a) && s.refillAccountLimit(id, a) == limit {
			current = evaluateSchedulingOptimization(settings, a, limit, now)
			result.EmergencyGroups = append(result.EmergencyGroups, AccountEmergencyGroupCapacity{
				GroupID: id, Concurrency: limit, EffectiveConcurrency: current.EffectiveConcurrency,
			})
		}
		// Nonpositive concurrency represents an unlimited cap, not the minimum.
		if !picked || selected.EffectiveConcurrency > 0 && (current.EffectiveConcurrency <= 0 || current.EffectiveConcurrency > selected.EffectiveConcurrency) {
			selected = current
		}
		picked = true
	}
	result.EffectiveConcurrency = selected.EffectiveConcurrency
	if settings.Enabled {
		result.Optimization = &selected
	}
	return result
}
