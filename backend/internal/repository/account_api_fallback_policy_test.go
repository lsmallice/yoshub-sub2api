//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountQuotaUpdateCannotStopConfiguredAPIFallback(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	usage, err := json.Marshal(map[string]any{"codex_7d_used_percent": 95.0,
		"codex_7d_reset_at": time.Now().Add(time.Hour).Format(time.RFC3339)})
	require.NoError(t, err)
	mock.ExpectQuery(`SELECT .* FROM "accounts" .* FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "type", "status", "schedulable", "credentials", "extra"}).
			AddRow(99, "openai", "apikey", "active", true, []byte(`{"account_scheduling_threshold":80}`), usage))
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(service.AccountRiskSettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"rules":{"7":{"config":{"enabled":true,"api_fallback":{"enabled":true,"account_id":99}}}}}`))
	blocked, changed, err := stopAccountAtSchedulingThreshold(context.Background(), client, 99)
	require.NoError(t, err)
	require.False(t, blocked)
	require.False(t, changed)
	require.NoError(t, mock.ExpectationsWereMet(), "the quota write path must read the fallback role and never write a scheduling stop")
}

func TestAccountAutoFastRechecksAPIFallbackBeforeWrite(t *testing.T) {
	for _, kind := range []string{"selected_since_evaluation", "ordinary_api", "restore_owned_flag"} {
		t.Run(kind, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
			mock.ExpectQuery("SELECT value FROM settings").WithArgs(service.AccountAutoFastSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
			groupID := int64(7)
			if kind == "restore_owned_flag" {
				groupID = 0
			} else {
				policy := sqlmock.NewRows([]string{"value"})
				if kind == "selected_since_evaluation" {
					policy.AddRow(`{"rules":{"7":{"config":{"enabled":true,"api_fallback":{"enabled":true,"account_id":99}}}}}`)
				}
				mock.ExpectQuery("SELECT value FROM settings WHERE key=\\$1 FOR SHARE").WithArgs(service.AccountRiskSettingKey).WillReturnRows(policy)
			}
			wantChange := kind != "selected_since_evaluation"
			if wantChange {
				mock.ExpectExec("UPDATE accounts SET extra=COALESCE").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			}
			mock.ExpectCommit()
			err = NewAccountAutoFastStore(db, nil).Update(context.Background(), func(_ *service.AccountAutoFastState, apply service.AccountAutoFastApply) error {
				changed, err := apply(groupID, &service.Account{ID: 99, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}, true)
				require.Equal(t, wantChange, changed)
				return err
			})
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
