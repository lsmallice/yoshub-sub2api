//go:build unit

package repository

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestFenduduManagedConfigConcurrentUpdatesPostgres(t *testing.T) {
	_, _, host, accounts, admin := rotationFixture(t)
	ctx := context.Background()
	a, err := admin.CreateAccount(ovhipv6.ForRefillRule(ctx, 17), &service.CreateAccountInput{
		Name: "managed", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, SkipDefaultGroupBind: true,
		Concurrency: 150, Priority: 1, ProxyMode: "ovh_ipv6",
		Credentials: map[string]any{"email": "fixture@example.test", "access_token": "old"},
		Extra: map[string]any{"refill_job_id": "original", "refill_supplier_id": "rvc_a", "import_source": "fendudu_api",
			"same_account_retry_count": 1, "openai_oauth_responses_websockets_v2_mode": "ctx_pool"},
	})
	require.NoError(t, err)
	initialProxy := *a.ProxyID
	revision := service.AccountRefillConfigRevision(a)
	start := make(chan struct{})
	var successes atomic.Int32
	var wg sync.WaitGroup
	errors := make(chan error, 3)
	for _, priority := range []int{2, 3} {
		wg.Add(1)
		go func(priority int) {
			defer wg.Done()
			<-start
			_, err := admin.UpdateAccount(ctx, a.ID, &service.UpdateAccountInput{RefillConfigRevision: revision, Priority: &priority})
			if err == nil {
				successes.Add(1)
			}
			errors <- err
		}(priority)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		priority, concurrency := 0, 10
		_, err := admin.UpdateAccount(adminaccess.WithLegacyKey(ctx), a.ID, &service.UpdateAccountInput{
			Priority: &priority, Concurrency: &concurrency, ProxyMode: "ovh_ipv6",
			Credentials: map[string]any{"email": "fixture@example.test", "access_token": "new"},
			Extra:       map[string]any{"same_account_retry_count": 3, "openai_oauth_responses_websockets_v2_mode": "off"},
		})
		errors <- err
	}()
	close(start)
	wg.Wait()
	close(errors)
	conflicts := 0
	for err := range errors {
		if err != nil {
			require.ErrorContains(t, err, "账号配置已变化")
			conflicts++
		}
	}
	require.EqualValues(t, 1, successes.Load())
	require.Equal(t, 1, conflicts)
	current, err := accounts.GetByID(ctx, a.ID)
	require.NoError(t, err)
	require.Contains(t, []int{2, 3}, current.Priority)
	require.Equal(t, 150, current.Concurrency)
	require.Equal(t, initialProxy, *current.ProxyID)
	require.Equal(t, "new", current.Credentials["access_token"])
	require.EqualValues(t, 1, current.Extra["same_account_retry_count"])
	require.Equal(t, "ctx_pool", current.Extra["openai_oauth_responses_websockets_v2_mode"])
	host.mu.Lock()
	issued := host.issued
	host.mu.Unlock()
	require.Equal(t, 1, issued, "late push must not allocate another IPv6 lease")
}
