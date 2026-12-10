//go:build unit

package service

import (
	"context"
	"maps"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/stretchr/testify/require"
)

func managedFenduduAccount() Account {
	proxy := int64(578)
	return Account{ID: 577, Name: "fixture", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
		ProxyID: &proxy, Concurrency: 150, Priority: 1, GroupIDs: []int64{2},
		Credentials: map[string]any{"email": "fixture@example.test", "access_token": "old", "refresh_token": "refresh", "model_mapping": map[string]string{"alias": "model"}},
		Extra: map[string]any{"refill_job_id": "job", "refill_supplier_id": "cycle", "import_source": "fendudu_api", "same_account_retry_count": 1,
			"openai_oauth_responses_websockets_v2_mode": "ctx_pool", "openai_oauth_responses_websockets_v2_enabled": true, "codex_fingerprint_mode": "off"}}
}

func TestFenduduLatePushPreservesLocalPolicyUnderLock(t *testing.T) {
	for _, keyctx := range []context.Context{
		adminaccess.WithLegacyKey(context.Background()),
		adminaccess.WithPrincipal(context.Background(), &adminaccess.Principal{KeyID: "supplier", Policy: adminaccess.Policy{FullAccess: true}}),
	} {
		t.Run(adminaccess.KeyIdentity(keyctx), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			a := managedFenduduAccount()
			repo := &refillAdoptTestRepository{t: t, account: a}
			admin := &adminServiceImpl{accountRepo: repo, entClient: dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))}
			mock.ExpectBegin()
			mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(a.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`SELECT id FROM accounts`).WithArgs(a.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`SELECT account_id FROM account_groups`).WithArgs(a.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			priority, concurrency := 0, 10
			updated, err := admin.UpdateAccount(keyctx, a.ID, &UpdateAccountInput{
				Name: "supplier default", Priority: &priority, Concurrency: &concurrency, ProxyMode: "ovh_ipv6",
				Credentials: map[string]any{"access_token": "fresh", "email": "fixture@example.test", "model_mapping": map[string]string{}},
				Extra:       map[string]any{"same_account_retry_count": 3, "openai_oauth_responses_websockets_v2_mode": "off"},
			})
			require.NoError(t, err)
			require.Equal(t, a.Priority, updated.Priority)
			require.Equal(t, a.Concurrency, updated.Concurrency)
			require.Equal(t, a.ProxyID, updated.ProxyID, "must not call the missing IPv6 allocator")
			require.Equal(t, a.Name, updated.Name)
			require.Equal(t, a.GroupIDs, updated.GroupIDs)
			require.Equal(t, "fresh", updated.Credentials["access_token"])
			require.Equal(t, "refresh", updated.Credentials["refresh_token"])
			require.Equal(t, a.Credentials["model_mapping"], updated.Credentials["model_mapping"])
			require.Equal(t, 1, updated.Extra["same_account_retry_count"])
			require.Equal(t, "ctx_pool", updated.Extra["openai_oauth_responses_websockets_v2_mode"])
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestFenduduEditRevisionAndExplicitAdministration(t *testing.T) {
	a := managedFenduduAccount()
	beforeAdoption := a
	beforeAdoption.Extra = map[string]any{}
	beforeAdoption.Priority = 0
	stale := AccountRefillConfigRevision(&beforeAdoption)
	input := &UpdateAccountInput{RefillConfigRevision: stale}
	_, err := guardRefillAccountInput(context.Background(), &a, input)
	require.ErrorContains(t, err, "账号配置已变化")
	_, err = guardRefillAccountInput(context.Background(), &a, &UpdateAccountInput{RequireRefillConfigRevision: true})
	require.ErrorContains(t, err, "页面版本过旧")
	input.RefillConfigRevision = AccountRefillConfigRevision(&a)
	for _, ctx := range []context.Context{context.Background(), adminaccess.WithLegacyKey(context.Background())} {
		result, err := guardRefillAccountInput(ctx, &a, input)
		require.NoError(t, err)
		require.Same(t, input, result, "deliberate current-version edits must remain possible")
	}
	input = &UpdateAccountInput{Credentials: map[string]any{"email": "other@example.test"}}
	_, err = guardRefillAccountInput(adminaccess.WithLegacyKey(context.Background()), &a, input)
	require.ErrorContains(t, err, "身份不匹配")
	other := a
	other.Extra = map[string]any{"refill_job_id": "job", "import_source": "muze_api"}
	result, err := guardRefillAccountInput(adminaccess.WithLegacyKey(context.Background()), &other, input)
	require.NoError(t, err)
	require.Same(t, input, result, "unrelated suppliers and API integrations are unchanged")
}

func TestRefillConfigRevisionIgnoresRuntimeChurn(t *testing.T) {
	a := managedFenduduAccount()
	before := AccountRefillConfigRevision(&a)
	a.Credentials["access_token"] = "refreshed"
	a.Credentials["expires_at"] = 2000000000
	a.Extra["codex_5h_used_percent"] = 99
	a.Extra["quota_used"] = 10
	a.Extra[AccountSourceExpiryExtraKey] = 2000000000
	a.UpdatedAt = time.Now()
	require.Equal(t, before, AccountRefillConfigRevision(&a))
	for _, field := range []string{"priority", "proxy", "concurrency", "group", "retry", "ws", "fingerprint"} {
		t.Run(field, func(t *testing.T) {
			changed := a
			changed.Extra = maps.Clone(a.Extra)
			switch field {
			case "priority":
				changed.Priority++
			case "proxy":
				changed.ProxyID = nil
			case "concurrency":
				changed.Concurrency++
			case "group":
				changed.GroupIDs = []int64{3}
			case "retry":
				changed.Extra["same_account_retry_count"] = 3
			case "ws":
				changed.Extra["openai_oauth_responses_websockets_v2_mode"] = "off"
			case "fingerprint":
				changed.Extra["codex_fingerprint_mode"] = "session"
			}
			require.NotEqual(t, before, AccountRefillConfigRevision(&changed))
		})
	}
}
