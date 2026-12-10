package repository

import (
	"context"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// CreateAccountProbeUsage deliberately bypasses customer billing and usage_logs.
// Its stable per-attempt request ID also protects lifetime totals on write retry.
func (r *usageLogRepository) CreateAccountProbeUsage(ctx context.Context, p *service.AccountProbeUsage) error {
	if p == nil || p.AccountID <= 0 || p.RequestID == "" {
		return fmt.Errorf("invalid account probe usage")
	}
	_, err := r.sql.ExecContext(ctx, `INSERT INTO account_probe_usage
		(request_id, account_id, group_id, model, upstream_model, input_tokens,
		 output_tokens, cache_read_tokens, total_cost, account_stats_cost,
		 account_rate_multiplier, duration_ms, upstream_endpoint, upstream_status,
		 completed, service_tier, reasoning_effort, created_at)
		VALUES ($1,$2,NULLIF($3,0),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT (request_id) DO NOTHING`,
		p.RequestID, p.AccountID, p.GroupID, p.Model, p.UpstreamModel,
		p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.TotalCost,
		p.AccountStatsCost, p.AccountRateMultiplier, p.DurationMs, p.UpstreamEndpoint,
		p.UpstreamStatus, p.Completed, p.ServiceTier, p.ReasoningEffort, p.CreatedAt)
	return err
}

func accountStatsSource(query string, accountID, userID, apiKeyID int64) string {
	if accountID > 0 && userID == 0 && apiKeyID == 0 {
		return strings.ReplaceAll(query, "FROM usage_logs", "FROM account_usage_stats_source")
	}
	return query
}
