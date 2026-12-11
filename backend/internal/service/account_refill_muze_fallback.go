package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
)

type AccountRefillMuzeFallbackConfig struct {
	Provider         string `json:"provider,omitempty"`
	Plan             string `json:"plan,omitempty"`
	Enabled          bool   `json:"enabled"`
	FailureThreshold int    `json:"failure_threshold"`
	TimeoutMinutes   int    `json:"timeout_minutes"`
}

func (c *AccountRefillMuzeFallbackConfig) enabled() bool { return c != nil && c.Enabled }

func (c *AccountRefillMuzeFallbackConfig) validate() error {
	if c != nil && !slices.Contains([]string{"", "1208", refillProviderMuze, refillProvider558669, refillProviderFendudu, refillProviderLL}, c.Provider) {
		return errors.New("备用号商无效")
	}
	if c != nil && (c.FailureThreshold < 1 || c.FailureThreshold > 100 || c.TimeoutMinutes < 1 || c.TimeoutMinutes > 1440) {
		return errors.New("备用补号：连续失败次数须为 1–100，等待时间须为 1–1440 分钟")
	}
	return nil
}

type accountRefillMuzeFallbackState struct {
	Shortage      *refillSupplyShortage `json:"supply_shortage,omitempty"`
	Since         time.Time             `json:"since"`
	LastAt        *time.Time            `json:"last_at,omitempty"`
	NextAttemptAt time.Time             `json:"next_attempt_at"`
	Message       string                `json:"message"`
}

type AccountRefillMuzeFallbackStatus struct {
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastAt              *time.Time `json:"last_at"`
	Message             string     `json:"message"`
}

func refillMuzeFallbackStatus(state *accountRefillState) AccountRefillMuzeFallbackStatus {
	failures := refillMuzeFailures(state)
	count := max(max(len(refillFailuresFor(failures, "")), len(refillFailuresFor(failures, refillProviderMuze))), len(refillFailuresFor(failures, refillProvider558669)))
	count = max(count, len(refillFailuresFor(failures, refillProviderFendudu)))
	count = max(count, len(refillFailuresFor(failures, refillProviderLL)))
	if shortage := state.MuzeFallback.Shortage; shortage != nil && shortage.BackupJobID == "" {
		count = max(count, shortage.Checks)
	}
	return AccountRefillMuzeFallbackStatus{count, state.MuzeFallback.LastAt, state.MuzeFallback.Message}
}

// Manual purchases and independent daily batches never drive this automatic
// rule. Unknown HTTP outcomes are not confirmed failures; their durable order
// creation time is handled by the independent timeout condition instead.
func refillPrimaryAutomaticJob(state *accountRefillState, j AccountRefillJob) bool {
	return (j.Provider == "" || j.Provider == refillProviderMuze || j.Provider == refillProvider558669 || j.Provider == refillProviderLL || j.activeFendudu()) && !j.isBackup() && j.ManualRequestID == "" && j.DailyBatchID == "" && j.Reason != "手动补号" &&
		j.GroupID == state.Config.GroupID && j.Mode == state.Config.Mode && j.RotationGeneration == state.RotationGeneration
}

func confirmedRefillFailure(j AccountRefillJob) bool {
	if j.Status != "failed" {
		return false
	}
	if j.Provider == refillProviderLL {
		return j.SupplierStatus == "rejected" && j.BillingStatus == "not_charged" && j.BudgetReleased
	}
	if j.Provider == refillProviderFendudu {
		return j.activeFendudu() && (j.SupplierStatus == "rejected" || j.SupplierStatus == "order_stopped" || confirmedFenduduPaymentFailure(j))
	}
	if j.Provider == refillProviderMuze {
		return j.SupplierStatus == "rejected" || j.SupplierID != "" && (j.SupplierStatus == "failed" || j.SupplierStatus == "returned" || j.SupplierRefundPhase == "returned")
	}
	return (j.Provider == "" || j.Provider == refillProvider558669) && j.SupplierStatus == "failed" && j.BudgetReleased && j.SupplierID != ""
}

func refillMuzeFailures(state *accountRefillState) []AccountRefillJob {
	cutoff := state.MuzeFallback.Since
	if state.MuzeFallback.LastAt != nil && state.MuzeFallback.LastAt.After(cutoff) {
		cutoff = *state.MuzeFallback.LastAt
	}
	for _, j := range state.Jobs {
		// Any completed delivery for this rule breaks the failure streak,
		// including manual and daily orders from either supplier.
		if j.GroupID == state.Config.GroupID && j.Status == "imported" && j.AccountID != 0 && j.FinishedAt != nil && j.FinishedAt.After(cutoff) {
			cutoff = *j.FinishedAt
		}
	}
	var failures []AccountRefillJob
	for _, j := range state.Jobs {
		if refillPrimaryAutomaticJob(state, j) && j.MuzeFallbackJobID == "" && j.AccountID == 0 && j.TimeoutIgnoredAt == nil &&
			confirmedRefillFailure(j) &&
			j.FinishedAt != nil && j.FinishedAt.After(cutoff) {
			failures = append(failures, j)
		}
	}
	slices.SortFunc(failures, func(a, b AccountRefillJob) int { return a.FinishedAt.Compare(*b.FinishedAt) })
	return failures
}

func refillFailuresFor(failures []AccountRefillJob, provider string) []AccountRefillJob {
	var selected []AccountRefillJob
	for _, j := range failures {
		if j.Provider == provider {
			selected = append(selected, j)
		}
	}
	return selected
}

func refillMuzeStalled(state *accountRefillState, j AccountRefillJob, now time.Time) bool {
	// Rotation timeouts use the shared timeout deadline and the next slot.
	// Switching to the opposite supplier here would skip repeated supplier steps.
	if state.Config.RotationEnabled {
		return false
	}
	return j.Provider != refillProvider558669 && j.Provider != refillProviderLL && j.SchedulingReleasedAt == nil && state.Config.MuzeFallback != nil && refillPrimaryAutomaticJob(state, j) && j.MuzeFallbackJobID == "" &&
		j.pending() && !j.awaitingStudioReceipt() && j.AccountID == 0 && !j.CreatedAt.IsZero() &&
		!now.Before(j.CreatedAt.Add(time.Duration(state.Config.MuzeFallback.TimeoutMinutes)*time.Minute))
}

// Keep the full capacity/lease calculation, including other groups' in-flight
// orders. Ignore only the primary orders this backup can actually replace.
func (s *AccountRefillService) muzeFallbackDemand(ctx context.Context, state *accountRefillState, primary string, now time.Time) (*accountRefillState, error) {
	probe := *state
	probe.Jobs = slices.Clone(state.Jobs)
	probe.ExpiryDemands = slices.Clone(state.ExpiryDemands)
	for i := range probe.Jobs {
		if probe.Jobs[i].Provider == primary && refillMuzeStalled(state, probe.Jobs[i], now) {
			probe.Jobs[i].MuzeFallbackJobID = "fallback-evaluation"
		}
	}
	if err := s.evaluate(ctx, &probe, now); err != nil {
		return nil, err
	}
	if state.Config.Mode == "interval" {
		probe.Evaluation.Needed = min(1, max(0, state.Config.MaxReady-probe.Evaluation.Ready-probe.Evaluation.Pending), max(0, state.Config.MaxInFlight-probe.Evaluation.Pending))
		if probe.Evaluation.waitingForReview {
			probe.Evaluation.Needed = 0
		}
	}
	return &probe, nil
}

func (s *AccountRefillService) runMuzeFallback(ctx context.Context, state *accountRefillState, now time.Time, persist func() error) (bool, error) {
	c := state.Config
	// Accepted rotation orders always yield to the next step after failure or
	// timeout. Only pre-order supply shortages may use the configured backup.
	if c.RotationEnabled || !c.MuzeFallback.enabled() || !c.Enabled || !c.MonitorEnabled || !c.PushEnabled {
		return false, nil
	}
	if err := c.Validate(); err != nil {
		return false, nil // Normal automation reports invalid configuration.
	}
	// A backup with an unknown result must be reconciled, never multiplied.
	for _, j := range state.Jobs {
		if j.isBackup() && j.pending() && !refillJobTimedOut(c, j, now) {
			return false, nil
		}
	}
	failures := refillMuzeFailures(state)
	var source *AccountRefillJob
	reason := ""
	for _, primary := range []string{"", refillProviderMuze, refillProvider558669, refillProviderFendudu, refillProviderLL} {
		streak := refillFailuresFor(failures, primary)
		if len(streak) < c.MuzeFallback.FailureThreshold {
			continue
		}
		candidate := &streak[len(streak)-1]
		if source == nil || candidate.FinishedAt.Before(*source.FinishedAt) {
			source = candidate
			reason = fmt.Sprintf("%s 自动补号连续失败 %d 次", refillProviderName(primary), len(streak))
		}
	}
	for i := range state.Jobs {
		j := &state.Jobs[i]
		if refillMuzeStalled(state, *j, now) && (source == nil || source.Status == "failed" || j.CreatedAt.Before(source.CreatedAt)) {
			source = j
			reason = fmt.Sprintf("主号商自动补号超过 %d 分钟仍未导入", c.MuzeFallback.TimeoutMinutes)
		}
	}
	if source == nil || now.Before(state.MuzeFallback.NextAttemptAt) {
		return false, nil
	}
	sourceJob := *source
	blocked := func(message string) (bool, error) {
		state.MuzeFallback.Message = message
		state.MuzeFallback.NextAttemptAt = time.Now().Add(time.Minute)
		return false, persist()
	}
	provider := c.backupProvider(sourceJob.Provider)
	if provider == sourceJob.Provider {
		return false, nil
	}
	if now.Before(state.providerBackoff(provider)) {
		return blocked(refillProviderName(provider) + " 正在退避，稍后重新检查备用补号")
	}
	probe, err := s.muzeFallbackDemand(ctx, state, sourceJob.Provider, now)
	if err != nil {
		return blocked(err.Error())
	}
	if probe.Evaluation.Needed <= 0 {
		return false, nil
	}
	if err := s.validateGroups(ctx, c); err != nil {
		return blocked(err.Error())
	}
	if _, err := s.selectProxy(ctx, c.Delivery); err != nil {
		return blocked(err.Error())
	}
	if state.Usage[now.In(refillTimezone).Format("2006-01-02")].Count >= c.DailyMaxCount {
		return blocked("备用补号已达到本日数量上限")
	}
	quote, connectionID, err := s.routedQuote(ctx, state, provider, c.backupPlan(), persist)
	if err != nil {
		if emergencyErr := s.checkRefillStock(ctx, state, err); emergencyErr != nil {
			return false, emergencyErr
		}
		return blocked(err.Error())
	}
	// Supplier quota requests can be slow. Recheck the actual gap immediately
	// before reserving the prepaid purchase, under the shared database lock.
	now = time.Now()
	probe, err = s.muzeFallbackDemand(ctx, state, sourceJob.Provider, now)
	if err != nil {
		return blocked(err.Error())
	}
	if probe.Evaluation.Needed <= 0 {
		return false, nil
	}
	if !state.canReserveRefill(provider, quote.Price, now) {
		return blocked("备用补号已达到本日数量或积分上限")
	}
	if err := s.enterRefillEmergency(ctx, state); err != nil {
		return false, err
	}
	grace := c.ImportExpiryGraceMinutes
	job := AccountRefillJob{ID: uuid.NewString(), Provider: provider, Price: quote.Price, PriceVersion: quote.PriceVersion, FallbackForJobID: sourceJob.ID,
		MuzeConnectionID: connectionID, MuzeProductID: quote.muzeProductID, MuzeStudio: quote.muzeStudio, ConfigRevision: state.Revision,
		Status: "submitting", Plan: quote.Plan, Mode: c.Mode, RotationGeneration: state.RotationGeneration,
		Reason: refillProviderName(provider) + "自动备用补号", ReasonDetail: fmt.Sprintf("%s。%s 原任务 %s 继续核对，%s 补入 1 个 %s。", reason, refillProviderName(sourceJob.Provider), refillSupplierTaskID(sourceJob), refillProviderName(provider), c.backupPlan()),
		GroupID: c.GroupID, Concurrency: c.importConcurrencyForQuote(*quote), DeliveryGroupIDs: slices.Clone(c.DeliveryGroupIDs),
		DeliveryConfig: c.Delivery, ExpiryGraceMinutes: &grace, CreatedAt: now, UpdatedAt: now, NextAttemptAt: now}
	for i := range state.Jobs {
		j := &state.Jobs[i]
		if j.Provider == sourceJob.Provider && (refillMuzeStalled(state, *j, now) || slices.ContainsFunc(failures, func(f AccountRefillJob) bool { return f.ID == j.ID })) {
			j.MuzeFallbackJobID = job.ID
			if j.pending() {
				j.TimeoutIgnoredAt = &now
			}
			if j.ReplacementPending {
				j.ReplacementPending, j.ReplacementJobID = false, job.ID
			}
		}
	}
	state.Evaluation, state.ExpiryDemands = probe.Evaluation, probe.ExpiryDemands
	claimRefillExpiryDemand(state, &job, -1)
	if c.Mode == "interval" && sourceJob.Status == "failed" {
		state.IntervalRemaining = max(0, state.IntervalRemaining-1)
	}
	state.addRefillBudget(job)
	stampRefillSupplierJob(&job, state)
	state.Jobs = trimAccountRefillJobs(append([]AccountRefillJob{job}, state.Jobs...), now)
	state.LastSubmitAt = now
	state.MuzeFallback.Shortage = nil
	state.MuzeFallback.LastAt = &now
	state.MuzeFallback.NextAttemptAt = time.Time{}
	state.MuzeFallback.Message = reason + "，已创建 " + refillProviderName(provider) + " " + c.backupPlan() + " 备用订单"
	state.Message = state.MuzeFallback.Message
	if err := persist(); err != nil {
		return true, err
	}
	var token string
	if provider == "" {
		token, err = s.encryptor.Decrypt(state.EncryptedToken)
		if err != nil {
			return true, err
		}
	}
	return true, s.submitRefillReservation(ctx, state, &state.Jobs[0], token, persist)
}
