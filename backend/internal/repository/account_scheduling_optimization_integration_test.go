//go:build integration

package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSchedulingOptimizationCapacityProjection(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	repo := newAccountRepositoryWithSQL(client, tx, nil)
	group := mustCreateGroup(t, client, &service.Group{Name: "quota-capacity", Platform: service.PlatformOpenAI})
	a := mustCreateAccount(t, client, &service.Account{Name: "quota-capacity", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Concurrency: 100, Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{"email": "owner@example.com", "chatgpt_account_id": "acct-1", "workspace_id": "workspace-1", "access_token": "must-not-project"},
		Extra:       map[string]any{"codex_7d_used_percent": 95.0, "codex_7d_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339)},
	})
	require.NoError(t, repo.BindGroups(ctx, a.ID, []int64{group.ID}))
	rows, err := repo.ListSchedulableCapacityByGroupIDs(ctx, []int64{group.ID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, service.PlatformOpenAI, rows[0].Platform)
	require.Equal(t, service.AccountTypeOAuth, rows[0].Type)
	require.Equal(t, "owner@example.com", rows[0].Credentials["email"])
	require.Equal(t, "workspace-1", rows[0].Credentials["workspace_id"])
	require.NotContains(t, rows[0].Credentials, "access_token")
	require.Equal(t, 95.0, rows[0].Extra["codex_7d_used_percent"])
}

type schedulingOptimizationFixtureReader struct{ account *service.Account }

func (r *schedulingOptimizationFixtureReader) GetAccount(context.Context, int64) (*service.Account, error) {
	return r.account, nil
}

func TestSchedulingOptimizationRedisAdmission(t *testing.T) {
	ctx := context.Background()
	settings := service.NewSettingService(NewSettingRepository(testEntTx(t).Client()), nil)
	_, err := settings.SetSchedulingOptimization(ctx, service.SchedulingOptimizationSettings{
		Enabled: true, MinConcurrency: 1, Rules: []service.SchedulingOptimizationRule{{UsedPercent: 90, ReduceBy: 10}, {UsedPercent: 95, ReduceBy: 20}},
	})
	require.NoError(t, err)
	a := &service.Account{ID: 555, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Concurrency: 100,
		Extra: map[string]any{"codex_7d_used_percent": 95.0, "codex_7d_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339)}}
	cache := NewConcurrencyCache(testRedis(t), 15, 900)
	svc := service.NewConcurrencyService(cache)
	svc.SetSchedulingOptimization(settings, &schedulingOptimizationFixtureReader{a})
	releases := []func(){}
	t.Cleanup(func() {
		for _, release := range releases {
			release()
		}
	})
	contend := func(attempts, expected int) {
		t.Helper()
		var wg sync.WaitGroup
		results := make(chan *service.AcquireResult, attempts)
		errs := make(chan error, attempts)
		start := make(chan struct{})
		for range attempts {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				result, e := svc.AcquireAccountSlot(ctx, a.ID, 100)
				results <- result
				errs <- e
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		close(errs)
		for e := range errs {
			require.NoError(t, e)
		}
		admitted := 0
		for result := range results {
			if result.Acquired {
				admitted++
				releases = append(releases, result.ReleaseFunc)
			}
		}
		require.Equal(t, expected, admitted)
		count, e := cache.GetAccountConcurrency(ctx, a.ID)
		require.NoError(t, e)
		require.Equal(t, len(releases), count)
	}
	contend(200, 70)
	a.Extra["codex_7d_used_percent"] = 90.0
	contend(50, 20)
	a.Extra["codex_7d_used_percent"] = 0.0
	contend(50, 10)
	a.Concurrency = 80
	contend(20, 0) // Reductions never evict the 100 requests already in flight.
}
