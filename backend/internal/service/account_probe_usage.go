package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// AccountProbeUsage is operator expense only. It carries no customer identity,
// balance debit, prompt, response text, or upstream credentials.
type AccountProbeUsage struct {
	RequestID, Model, UpstreamModel, UpstreamEndpoint string
	AccountID, GroupID                                int64
	InputTokens, OutputTokens, CacheReadTokens        int
	TotalCost                                         float64
	AccountStatsCost                                  *float64
	AccountRateMultiplier                             float64
	DurationMs, UpstreamStatus                        int
	Completed                                         bool
	ServiceTier, ReasoningEffort                      string
	CreatedAt                                         time.Time
}

type accountProbeUsageWriter interface {
	CreateAccountProbeUsage(context.Context, *AccountProbeUsage) error
}

func startRiskProbeAttempt(ctx context.Context, model, endpoint string) {
	if call := riskProbeForContext(ctx); call != nil {
		call.startedAt = time.Now().UTC()
		call.upstreamModel, call.endpoint = model, endpoint
	}
}

func (s *AccountTestService) recordRiskProbeUsage(ctx context.Context, a *Account, call *riskProbeCall) {
	if call.startedAt.IsZero() || s.openaiGatewayService == nil {
		return // Validation/local rejection made no upstream attempt.
	}
	gateway := s.openaiGatewayService
	writer, ok := gateway.usageLogRepo.(accountProbeUsageWriter)
	if !ok {
		return
	}
	r := call.result
	groupID, _ := ctx.Value(risk401GroupKey{}).(int64)
	cached := min(max(0, r.CacheReadTokens), max(0, r.InputTokens))
	row := &AccountProbeUsage{
		RequestID: "risk-probe:" + uuid.NewString(), AccountID: a.ID, GroupID: groupID,
		Model: call.config.Model, UpstreamModel: call.upstreamModel, UpstreamEndpoint: call.endpoint,
		InputTokens: max(0, r.InputTokens) - cached, OutputTokens: max(0, r.OutputTokens), CacheReadTokens: cached,
		AccountRateMultiplier: a.BillingRateMultiplier(), CreatedAt: call.startedAt,
		DurationMs: int(time.Since(call.startedAt).Milliseconds()), UpstreamStatus: r.UpstreamStatus,
		Completed: r.Completed, ServiceTier: r.ServiceTier, ReasoningEffort: call.config.ReasoningEffort,
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// A failure without reported usage has unknown cost, never invented tokens.
	if gateway.billingService != nil && (r.UsageReported || r.Completed) {
		tokens := UsageTokens{InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: cached}
		gate := openAILongContextBillingGate(a)
		key := &APIKey{}
		if groupID > 0 && gateway.channelService != nil && gateway.channelService.groupRepo != nil {
			key.Group, _ = gateway.channelService.groupRepo.GetByID(writeCtx, groupID)
		}
		cost, err := gateway.calculateOpenAIRecordUsageTokenCost(writeCtx, key, row.UpstreamModel, 1,
			row.CreatedAt, tokens, row.ServiceTier, row.ReasoningEffort, gate, false)
		if err == nil && cost != nil {
			row.TotalCost = cost.TotalCost
		} else {
			slog.Warn("account risk probe pricing unavailable", "account_id", a.ID, "model", row.UpstreamModel)
		}
		row.AccountStatsCost = resolveAccountStatsCost(writeCtx, gateway.channelService, gateway.billingService,
			a.ID, groupID, row.UpstreamModel, tokens, 1, row.TotalCost, row.ServiceTier,
			row.CreatedAt, accountStatsLongContextPricingEnabled(gate), 1, row.ReasoningEffort)
		if row.AccountStatsCost == nil {
			row.AccountStatsCost = tryModelFilePricing(gateway.billingService, row.UpstreamModel, tokens,
				row.ServiceTier, row.CreatedAt, accountStatsLongContextPricingEnabled(gate), row.ReasoningEffort)
		}
	}
	// Retry only the idempotent write, never the upstream generation.
	for attempt := 0; attempt < 3; attempt++ {
		if err := writer.CreateAccountProbeUsage(writeCtx, row); err == nil {
			return
		}
		if writeCtx.Err() != nil {
			break
		}
	}
	slog.Error("account risk probe usage could not be saved", "account_id", a.ID, "request_id", row.RequestID)
}
