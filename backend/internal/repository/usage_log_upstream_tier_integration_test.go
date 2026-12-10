//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestUsageLog_UpstreamServiceTierPersistence(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := newUsageLogRepositoryWithSQL(client, integrationDB)
	user := mustCreateUser(t, client, &service.User{Email: uuid.NewString() + "@example.com"})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: uuid.NewString(), Name: "tier"})
	account := mustCreateAccount(t, client, &service.Account{Name: "tier-" + uuid.NewString()})
	for _, mode := range []string{"single", "batch", "best_effort", "historical"} {
		t.Run(mode, func(t *testing.T) {
			upstream := "priority"
			cost := 0.0937048
			log := &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID,
				RequestID: uuid.NewString(), Model: "gpt-6.2-sol", TotalCost: 0.0468524, ActualCost: 0.006559336,
				UpstreamServiceTier: &upstream, AccountStatsCost: &cost, CreatedAt: time.Now().UTC()}
			if mode == "historical" {
				log.UpstreamServiceTier = nil
			}
			switch mode {
			case "single":
				_, err := repo.createSingle(ctx, integrationDB, log)
				require.NoError(t, err)
			case "best_effort":
				require.NoError(t, repo.CreateBestEffort(ctx, log))
			default:
				_, err := repo.Create(ctx, log)
				require.NoError(t, err)
			}
			var id int64
			require.Eventually(t, func() bool {
				return integrationDB.QueryRowContext(ctx, "SELECT id FROM usage_logs WHERE request_id=$1 AND api_key_id=$2", log.RequestID, key.ID).Scan(&id) == nil
			}, time.Second*5, time.Millisecond*10)
			got, err := repo.GetByID(ctx, id)
			require.NoError(t, err)
			require.Nil(t, got.ServiceTier)
			require.Equal(t, log.UpstreamServiceTier, got.UpstreamServiceTier)
			require.InDelta(t, log.TotalCost, got.TotalCost, 1e-8)
			require.InDelta(t, cost, *got.AccountStatsCost, 1e-8)
		})
	}
	// Repeat startup migrations to verify idempotency against a populated DB.
	require.NoError(t, ApplyMigrations(ctx, integrationDB))
}

func TestUsageLog_UpstreamServiceTierUpgrade(t *testing.T) {
	_ = testEntClient(t)
	ctx := context.Background()
	tx, err := integrationDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	// The temporary table shadows the real table, exercising exactly the new
	// migration against old rows without touching other integration fixtures.
	_, err = tx.ExecContext(ctx, `CREATE TEMP TABLE usage_logs (id BIGINT, total_cost NUMERIC);
		INSERT INTO usage_logs VALUES (1, 0.0937048)`)
	require.NoError(t, err)
	ddl, err := migrations.FS.ReadFile("268_usage_log_upstream_service_tier.sql")
	require.NoError(t, err)
	for range 2 {
		_, err = tx.ExecContext(ctx, string(ddl))
		require.NoError(t, err)
	}
	var preserved bool
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT total_cost=0.0937048 AND upstream_service_tier IS NULL FROM usage_logs WHERE id=1`).Scan(&preserved))
	require.True(t, preserved)
	// Old and new processes can both insert during a rolling cutover.
	_, err = tx.ExecContext(ctx, `INSERT INTO usage_logs (id,total_cost) VALUES (2,0.2);
		INSERT INTO usage_logs (id,total_cost,upstream_service_tier) VALUES (3,0.3,'priority')`)
	require.NoError(t, err)
}
