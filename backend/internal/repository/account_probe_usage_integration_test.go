//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountProbeUsageIncludedInAccountStatsOnly(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	r := newUsageLogRepositoryWithSQL(client, tx)
	u := mustCreateUser(t, client, &service.User{Email: "risk-usage@test.com"})
	k := mustCreateApiKey(t, client, &service.APIKey{UserID: u.ID, Key: "sk-risk-usage", Name: "risk-usage"})
	a := mustCreateAccount(t, client, &service.Account{Name: "risk-usage"})
	now := time.Now().UTC()
	_, err := r.Create(ctx, &service.UsageLog{UserID: u.ID, APIKeyID: k.ID, AccountID: a.ID, RequestID: "customer", Model: "gpt-5", InputTokens: 10, TotalCost: 1, ActualCost: 2, CreatedAt: now})
	require.NoError(t, err)
	cost := 3.0
	probe := &service.AccountProbeUsage{RequestID: "probe-1", AccountID: a.ID, Model: "gpt-5", UpstreamModel: "gpt-5", InputTokens: 20, OutputTokens: 5, CacheReadTokens: 10, TotalCost: 2, AccountStatsCost: &cost, AccountRateMultiplier: 2, CreatedAt: now, UpstreamEndpoint: "/v1/responses", UpstreamStatus: 200, Completed: true}
	for range 2 {
		require.NoError(t, r.CreateAccountProbeUsage(ctx, probe))
	}
	failed := &service.AccountProbeUsage{RequestID: "probe-2", AccountID: a.ID, Model: "gpt-5", UpstreamModel: "gpt-5", AccountRateMultiplier: 1, CreatedAt: now, UpstreamEndpoint: "/v1/responses", UpstreamStatus: 429}
	require.NoError(t, r.CreateAccountProbeUsage(ctx, failed))
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	window, err := r.GetAccountWindowStats(ctx, a.ID, start)
	require.NoError(t, err)
	require.Equal(t, int64(3), window.Requests)
	require.Equal(t, int64(45), window.Tokens)
	require.InDelta(t, 7, window.Cost, 1e-9)
	require.InDelta(t, 3, window.StandardCost, 1e-9)
	require.InDelta(t, 2, window.UserCost, 1e-9)
	today, err := r.GetAccountTodayStats(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, window, today)
	batch, err := r.GetAccountWindowStatsBatch(ctx, []int64{a.ID}, start)
	require.NoError(t, err)
	require.Equal(t, window, batch[a.ID])
	lifetime, err := r.GetAccountLifetimeStatsBatch(ctx, []int64{a.ID})
	require.NoError(t, err)
	require.Equal(t, window, lifetime[a.ID])
	history, err := r.GetAccountUsageStats(ctx, a.ID, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(3), history.Summary.TotalRequests)
	require.InDelta(t, 7, history.Summary.TotalCost, 1e-9)
	require.Len(t, history.Models, 1)
	require.Equal(t, int64(3), history.Models[0].Requests)
	var endpointRequests int64
	for _, ep := range history.Endpoints {
		endpointRequests += ep.Requests
	}
	require.Equal(t, int64(3), endpointRequests)
	user, err := r.GetUserStatsAggregated(ctx, u.ID, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(1), user.TotalRequests)
	require.InDelta(t, 2, user.TotalActualCost, 1e-9)
	key, err := r.GetAPIKeyStatsAggregated(ctx, k.ID, start, end)
	require.NoError(t, err)
	require.Equal(t, int64(1), key.TotalRequests)
	filtered, err := r.GetModelStatsWithFilters(ctx, start, end, u.ID, 0, a.ID, 0, nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), filtered[0].Requests)
	var count int
	require.NoError(t, scanSingleRow(ctx, tx, "SELECT count(*) FROM usage_logs WHERE account_id=$1", []any{a.ID}, &count))
	require.Equal(t, 1, count)
}
