package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const SettingKeySchedulingOptimization = "yoshub_scheduling_optimization"
const schedulingOptimizationCacheTTL = 5 * time.Second

type SchedulingOptimizationRule struct {
	UsedPercent float64 `json:"used_percent"`
	ReduceBy    int     `json:"reduce_by"`
}

type SchedulingOptimizationSettings struct {
	Enabled        bool                         `json:"enabled"`
	MinConcurrency int                          `json:"min_concurrency"`
	Rules          []SchedulingOptimizationRule `json:"rules"`
}

type cachedSchedulingOptimization struct {
	settings  SchedulingOptimizationSettings
	expiresAt time.Time
}

func defaultSchedulingOptimization() SchedulingOptimizationSettings {
	return SchedulingOptimizationSettings{MinConcurrency: 1, Rules: []SchedulingOptimizationRule{
		{UsedPercent: 90, ReduceBy: 10}, {UsedPercent: 95, ReduceBy: 20},
	}}
}

func normalizeSchedulingOptimization(in SchedulingOptimizationSettings) (SchedulingOptimizationSettings, error) {
	invalid := func(message string) (SchedulingOptimizationSettings, error) {
		return SchedulingOptimizationSettings{}, infraerrors.BadRequest("INVALID_SCHEDULING_OPTIMIZATION", message)
	}
	if in.MinConcurrency < 1 || in.MinConcurrency > 1000000 {
		return invalid("最低保留并发须为 1–1000000 的整数")
	}
	if len(in.Rules) > 100 || (in.Enabled && len(in.Rules) == 0) {
		return invalid("最多配置 100 条规则，启用时至少保留一条规则")
	}
	in.Rules = append([]SchedulingOptimizationRule{}, in.Rules...)
	for _, rule := range in.Rules {
		if math.IsNaN(rule.UsedPercent) || math.IsInf(rule.UsedPercent, 0) || rule.UsedPercent <= 0 || rule.UsedPercent > 100 {
			return invalid("7D 已使用比例须大于 0 且不超过 100%")
		}
		if rule.ReduceBy < 1 || rule.ReduceBy > 1000000 {
			return invalid("每档减少并发须为 1–1000000 的整数")
		}
	}
	sort.Slice(in.Rules, func(i, j int) bool { return in.Rules[i].UsedPercent < in.Rules[j].UsedPercent })
	for i := 1; i < len(in.Rules); i++ {
		if in.Rules[i].UsedPercent == in.Rules[i-1].UsedPercent {
			return invalid("同一已使用比例不能重复配置")
		}
	}
	return in, nil
}

func (s *SettingService) readSchedulingOptimization(ctx context.Context) (SchedulingOptimizationSettings, error) {
	defaults := defaultSchedulingOptimization()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeySchedulingOptimization)
	if errors.Is(err, ErrSettingNotFound) || (err == nil && strings.TrimSpace(raw) == "") {
		return defaults, nil
	}
	if err != nil {
		return defaults, err
	}
	var settings SchedulingOptimizationSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return defaults, fmt.Errorf("decode scheduling optimization: %w", err)
	}
	return normalizeSchedulingOptimization(settings)
}

func (s *SettingService) GetSchedulingOptimization(ctx context.Context) (SchedulingOptimizationSettings, error) {
	if s == nil {
		return defaultSchedulingOptimization(), nil
	}
	s.schedulingOptimizationMu.Lock()
	defer s.schedulingOptimizationMu.Unlock()
	settings, err := s.readSchedulingOptimization(ctx)
	if err == nil {
		s.schedulingOptimizationCache.Store(&cachedSchedulingOptimization{settings: settings, expiresAt: time.Now().Add(schedulingOptimizationCacheTTL)})
	}
	// The cache owns its rule slice; callers must not mutate it.
	settings.Rules = append([]SchedulingOptimizationRule{}, settings.Rules...)
	return settings, err
}

func (s *SettingService) SetSchedulingOptimization(ctx context.Context, settings SchedulingOptimizationSettings) (SchedulingOptimizationSettings, error) {
	settings, err := normalizeSchedulingOptimization(settings)
	if err != nil {
		return settings, err
	}
	if s == nil || s.settingRepo == nil {
		return settings, fmt.Errorf("scheduling optimization settings are unavailable")
	}
	s.schedulingOptimizationMu.Lock()
	defer s.schedulingOptimizationMu.Unlock()
	body, err := json.Marshal(settings)
	if err != nil {
		return settings, err
	}
	if err := s.settingRepo.Set(ctx, SettingKeySchedulingOptimization, string(body)); err != nil {
		return settings, err
	}
	s.schedulingOptimizationCache.Store(&cachedSchedulingOptimization{settings: settings, expiresAt: time.Now().Add(schedulingOptimizationCacheTTL)})
	settings.Rules = append([]SchedulingOptimizationRule{}, settings.Rules...)
	return settings, nil
}

// The last successful value survives transient storage errors. A save and a
// refresh share a mutex so an old in-flight read cannot overwrite a new save.
func (s *SettingService) schedulingOptimization(ctx context.Context) SchedulingOptimizationSettings {
	if s == nil || s.settingRepo == nil {
		return SchedulingOptimizationSettings{}
	}
	cached := s.schedulingOptimizationCache.Load()
	if cached != nil && time.Now().Before(cached.expiresAt) {
		return cached.settings
	}
	if cached != nil && !s.schedulingOptimizationMu.TryLock() {
		return cached.settings
	}
	if cached == nil {
		s.schedulingOptimizationMu.Lock()
	}
	defer s.schedulingOptimizationMu.Unlock()
	cached = s.schedulingOptimizationCache.Load()
	if cached != nil && time.Now().Before(cached.expiresAt) {
		return cached.settings
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	settings, err := s.readSchedulingOptimization(dbCtx)
	if err != nil {
		settings = defaultSchedulingOptimization()
		if cached != nil {
			settings = cached.settings
		}
	}
	s.schedulingOptimizationCache.Store(&cachedSchedulingOptimization{settings: settings, expiresAt: time.Now().Add(schedulingOptimizationCacheTTL)})
	return settings
}
