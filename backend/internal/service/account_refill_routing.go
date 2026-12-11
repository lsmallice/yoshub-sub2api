package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

const retiredRefillProvider = "fendudu"

// The empty job provider is the on-disk identifier for 1208, including old orders.
func (c AccountRefillConfig) automaticProvider() string {
	if c.PrimaryProvider == refillProviderLL {
		return refillProviderLL
	}
	if c.PrimaryProvider == refillProviderFendudu {
		return refillProviderFendudu
	}
	if c.PrimaryProvider == refillProvider558669 {
		return refillProvider558669
	}
	if c.PrimaryProvider == refillProviderMuze {
		return refillProviderMuze
	}
	return ""
}
func otherRefillProvider(primary string) string {
	if primary == refillProviderMuze {
		return ""
	}
	return refillProviderMuze
}
func refillPublicProvider(provider string) string {
	if provider == refillProviderLL {
		return provider
	}
	if provider == refillProviderFendudu {
		return provider
	}
	if provider == refillProvider558669 {
		return provider
	}
	if provider == refillProviderMuze {
		return refillProviderMuze
	}
	return "1208"
}
func refillProviderName(provider string) string {
	if provider == refillProviderLL {
		return "LL"
	}
	if provider == refillProviderFendudu {
		return "粉嘟嘟"
	}
	if provider == refillProvider558669 {
		return provider
	}
	if provider == refillProviderMuze {
		return "Muze"
	}
	return "1208"
}
func (state *accountRefillState) providerBackoff(provider string) time.Time {
	if provider == refillProviderLL {
		return state.LL.RetryAt
	}
	if provider == refillProviderFendudu {
		return state.Fendudu.RetryAt
	}
	if provider == refillProvider558669 {
		return state.Supplier558669.RetryAt
	}
	if provider == refillProviderMuze {
		return state.Muze.RetryAt
	}
	return state.ProviderRetryAt
}

// The legacy token and connection are deliberately excluded. Only rule settings
// and links accounting for an already triggered backup are portable.
func migrateRetiredRefillProvider(raw string, state *accountRefillState) error {
	var legacy struct {
		Config struct {
			Fallback *AccountRefillMuzeFallbackConfig `json:"fendudu_fallback"`
		}
		Fallback *accountRefillMuzeFallbackState `json:"fendudu_fallback"`
		Current  *accountRefillMuzeFallbackState `json:"muze_fallback"`
		Jobs     []struct {
			FallbackID string `json:"fendudu_fallback_job_id"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		return errors.New("无法读取旧号商补号规则")
	}
	if state.Config.MuzeFallback == nil {
		state.Config.MuzeFallback = legacy.Config.Fallback
	}
	if legacy.Current == nil && legacy.Fallback != nil {
		state.MuzeFallback = *legacy.Fallback
		state.MuzeFallback.NextAttemptAt = time.Time{}
	}
	for i := range state.Jobs {
		j := &state.Jobs[i]
		if j.MuzeFallbackJobID == "" && i < len(legacy.Jobs) {
			j.MuzeFallbackJobID = legacy.Jobs[i].FallbackID
		}
		if j.legacyFendudu() && j.pending() {
			j.Status = "blocked"
			j.Error = "旧号商订单已停止自动核对，请到原号商确认结果"
		}
	}
	return nil
}

// Reserve in the supplier's native unit. 1208 uses wallet points; Muze uses
// prepaid units and a concrete destination captured with the order.
func (s *AccountRefillService) routedQuote(ctx context.Context, state *accountRefillState, provider, plan string, persist func() error) (*RefillQuote, string, error) {
	if time.Now().Before(state.providerBackoff(provider)) {
		return nil, "", invalidManualRefill(refillProviderName(provider) + " 正在退避")
	}
	if provider == refillProviderLL {
		quotes, err := s.llPurchaseQuote(ctx, state, []string{plan}, persist)
		if err != nil {
			return nil, "", err
		}
		return &quotes[0], "", nil
	}
	if provider == refillProviderFendudu {
		q, err := s.fenduduManualQuote(ctx, state, plan, persist)
		return q, state.Fendudu.ConnectionID, err
	}
	if provider == refillProviderMuze {
		return s.singleMuzeQuote(ctx, state, plan, false, persist)
	}
	if provider == refillProvider558669 {
		q, err := s.quote558669(ctx, state, plan, persist)
		return q, "", err
	}
	q, err := s.manualRefillQuote(ctx, state, plan, persist)
	return q, "", err
}

func (s *AccountRefillService) submitRefillReservation(ctx context.Context, state *accountRefillState, j *AccountRefillJob, token string, persist func() error) error {
	if j.Provider == refillProviderLL {
		return s.advanceLL(ctx, state, j, persist)
	}
	if j.Provider == refillProviderFendudu {
		return s.advanceFenduduJob(ctx, state, j, time.Now(), persist)
	}
	if j.Provider == refillProvider558669 {
		return s.advance558669(ctx, state, j, persist)
	}
	if j.Provider == refillProviderMuze {
		return s.advanceMuzeJob(ctx, state, j, time.Now(), persist)
	}
	return s.advance(ctx, token, state, j, persist)
}

// A documented refusal to supply a plan is distinct from a failed HTTP read or
// local reservations. Only the former can drive stock-based supplier failover.
type refillSupplyUnavailable struct {
	stock bool
	*ManualAccountRefillValidationError
}

func (e *refillSupplyUnavailable) Unwrap() error { return e.ManualAccountRefillValidationError }
func supplyUnavailable(message string) error {
	return &refillSupplyUnavailable{ManualAccountRefillValidationError: &ManualAccountRefillValidationError{Message: message}}
}

func refillStockUnavailable(message string) error {
	return &refillSupplyUnavailable{stock: true, ManualAccountRefillValidationError: &ManualAccountRefillValidationError{Message: message}}
}

type refillSupplyShortage struct {
	Provider    string    `json:"provider,omitempty"`
	BackupJobID string    `json:"backup_job_id,omitempty"`
	Plan        string    `json:"plan"`
	FirstAt     time.Time `json:"first_at"`
	LastAt      time.Time `json:"last_at"`
	Checks      int       `json:"checks"`
}

func (s *AccountRefillService) automaticPrimaryQuote(ctx context.Context, state *accountRefillState, primary, plan string, persist func() error) (*RefillQuote, string, error) {
	if primary == refillProviderLL {
		return s.routedQuote(ctx, state, primary, plan, persist)
	}
	if primary == refillProviderFendudu {
		return s.routedQuote(ctx, state, primary, plan, persist)
	}
	if primary == refillProviderMuze {
		return s.routedQuote(ctx, state, refillProviderMuze, plan, persist)
	}
	if primary == refillProvider558669 {
		return s.routedQuote(ctx, state, primary, plan, persist)
	}
	if state.Catalog == nil {
		return nil, "", errors.New("缺少 1208 报价")
	}
	if state.Key != nil && (state.Key.Revoked || !state.Key.ExpiresAt.IsZero() && !state.Key.ExpiresAt.After(time.Now())) {
		return nil, "", errors.New("1208 API Key 已失效，请替换")
	}
	for i := range state.Catalog.Items {
		q := &state.Catalog.Items[i]
		if q.Service != "refill" || q.Plan != plan || !q.Enabled {
			continue
		}
		if math.IsNaN(q.Price) || math.IsInf(q.Price, 0) || q.Price < 0 || q.Price > state.Config.MaxUnitPrice {
			return nil, "", errors.New("当前单价超过允许上限或报价无效")
		}
		reserved, err := s.unsubmittedPoints(ctx, state)
		if err != nil {
			return nil, "", err
		}
		available := state.Catalog.Available
		if math.IsNaN(available) || math.IsInf(available, 0) {
			return nil, "", errors.New("1208 余额无效")
		}
		if available+1e-8 < q.Price+reserved {
			if err := s.notifyRefillBalance(ctx, state, available, q.Price+reserved, persist); err != nil {
				return nil, "", err
			}
			if available+1e-8 < q.Price {
				return nil, "", supplyUnavailable("1208 可用积分不足")
			}
			return nil, "", errors.New("1208 可用积分不足（含本地预占）")
		}
		return q, "", nil
	}
	return nil, "", refillStockUnavailable("1208 所选补号套餐暂不可用")
}

func (s *AccountRefillService) automaticQuote(ctx context.Context, state *accountRefillState, route refillRoute, now time.Time, persist func() error) (*RefillQuote, string, bool, error) {
	primary, plan := route.provider, route.plan
	q, connection, err := s.automaticPrimaryQuote(ctx, state, primary, plan, persist)
	if emergencyErr := s.checkRefillStock(ctx, state, err); emergencyErr != nil {
		return nil, "", false, emergencyErr
	}
	rule := state.Config.MuzeFallback
	if state.Config.backupProvider(primary) == primary {
		return q, connection, false, err
	}
	var unavailable *refillSupplyUnavailable
	shortage := state.MuzeFallback.Shortage
	if shortage != nil && shortage.Provider == "" { // Receipts written before per-step suppliers.
		shortage.Provider = refillPublicProvider(state.Config.automaticProvider())
	}
	supplier := refillPublicProvider(primary)
	if !rule.enabled() || !errors.As(err, &unavailable) {
		// Only uninterrupted observations of supplier shortage count. A failed
		// balance read cannot release an already funded backup for another POST.
		if !rule.enabled() || err == nil || (shortage != nil && shortage.BackupJobID == "") {
			state.MuzeFallback.Shortage = nil
		}
		return q, connection, false, err
	}
	if shortage != nil && shortage.Provider == supplier && shortage.Plan == plan && shortage.BackupJobID != "" {
		delivered := slices.ContainsFunc(state.Jobs, func(j AccountRefillJob) bool {
			return j.ID == shortage.BackupJobID && j.Status == "imported" && j.AccountID > 0
		})
		if !delivered {
			return nil, "", false, errors.New("本轮缺货已创建备用订单，等待主号商恢复或需求变化")
		}
		shortage = nil // A delivered backup covers its slot. Re-evaluate any remaining gap.
	}
	if shortage == nil || shortage.Provider != supplier || shortage.Plan != plan {
		shortage = &refillSupplyShortage{Provider: supplier, Plan: plan, FirstAt: now}
		state.MuzeFallback.Shortage = shortage
	}
	if shortage.Checks == 0 || now.Sub(shortage.LastAt) >= time.Duration(state.Config.CheckSeconds)*time.Second {
		shortage.Checks++
		shortage.LastAt = now
	}
	if shortage.Checks < rule.FailureThreshold && now.Before(shortage.FirstAt.Add(time.Duration(rule.TimeoutMinutes)*time.Minute)) {
		return nil, "", false, fmt.Errorf("%w，已连续确认 %d 次", err, shortage.Checks)
	}
	for _, j := range state.Jobs {
		if j.isBackup() && j.pending() {
			return nil, "", false, errors.New("等待在途备用订单完成")
		}
	}
	q, connection, err = s.routedQuote(ctx, state, state.Config.backupProvider(primary), state.Config.backupPlan(), persist)
	return q, connection, true, err
}
func (j AccountRefillJob) isBackup() bool { return j.FallbackForJobID != "" || j.SupplyFallback }

func (c AccountRefillConfig) backupProvider(primary string) string {
	if c.MuzeFallback != nil && c.MuzeFallback.Provider != "" {
		if c.MuzeFallback.Provider == "1208" {
			return ""
		}
		return c.MuzeFallback.Provider
	}
	return otherRefillProvider(primary)
}

func (c AccountRefillConfig) backupPlan() string {
	if c.MuzeFallback != nil && c.MuzeFallback.Plan != "" {
		return c.MuzeFallback.Plan
	}
	return "pro20x"
}

func validateRefillFallbackPlans(c AccountRefillConfig) error {
	if c.MuzeFallback == nil {
		return nil
	}
	providers := []string{c.automaticProvider()}
	if c.RotationEnabled {
		cursor := 0
		for _, step := range c.Rotation {
			providers = append(providers, refillNextRoute(c, cursor).provider)
			cursor += step.Count
		}
	}
	for _, primary := range providers {
		if !validRefillProviderPlan(c.backupProvider(primary), c.backupPlan()) {
			return errors.New("备用套餐不适用于所选号商，请选择对应套餐；混合轮转可指定固定备用号商")
		}
	}
	return nil
}

func validateRefillFallbackConnections(c AccountRefillConfig, state *accountRefillState) error {
	if !c.MuzeFallback.enabled() {
		return nil
	}
	providers := []string{c.automaticProvider()}
	if c.RotationEnabled {
		for cursor := 0; cursor < refillRotationLength(c); cursor++ {
			providers = append(providers, refillNextRoute(c, cursor).provider)
		}
	}
	for _, p := range providers {
		for _, selected := range []string{p, c.backupProvider(p)} {
			configured := selected == refillProviderLL && state.LL.EncryptedToken != "" || selected == refillProviderFendudu && state.Fendudu.EncryptedToken != "" || selected == refillProviderMuze && state.Muze.EncryptedToken != "" || selected == refillProvider558669 && state.Supplier558669.EncryptedToken != "" || selected == "" && state.EncryptedToken != ""
			if !configured {
				if selected == refillProviderFendudu {
					return errors.New("请先保存粉嘟嘟连接设置")
				}
				if selected == refillProviderMuze {
					return errors.New("启用备用补号前请先保存muze连接设置")
				}
				return errors.New("启用备用补号前请先配置 " + refillProviderName(selected) + " API Key")
			}
		}
	}
	return nil
}
