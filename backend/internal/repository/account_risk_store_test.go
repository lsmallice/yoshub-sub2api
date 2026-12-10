//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountRiskRolloutMarkerBlocksWritesBeforeDatabase(t *testing.T) {
	base := filepath.Join(t.TempDir(), "refill.pause")
	t.Setenv("SUB2API_REFILL_PAUSE_FILE", base)
	require.NoError(t, os.WriteFile(base+".risk", []byte("rollout"), 0600))
	store := &accountRiskStore{}
	require.ErrorIs(t, store.Update(context.Background(), func(*service.AccountRiskState, service.AccountRiskScheduling) error {
		t.Fatal("paused candidate must not mutate shared risk state")
		return nil
	}), service.ErrAccountRiskBusy)
}

func TestAccountRiskFallbackPolicyReadsOnlyRoleConfiguration(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := NewAccountRiskStore(db, nil).(*accountRiskStore)
	// Old optional fields and unrelated historical state must not affect role lookup.
	raw := `{"rules":{"7":{"config":{"enabled":true,"api_fallback":{"enabled":true,"account_id":99}},"events":[{"id":"old"}]},"8":{"config":{"enabled":false,"api_fallback":{"enabled":true,"account_id":100}}}}}`
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(service.AccountRiskSettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(raw))
	state, err := store.ReadAPIFallbackPolicy(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 99, state.Rules[7].Config.APIFallback.AccountID)
	require.True(t, state.Rules[7].Config.Enabled)
	require.False(t, state.Rules[8].Config.Enabled)
	require.Empty(t, state.Rules[7].Events)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRisk401AlertTarget(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := NewAccountRiskStore(db, nil)
	cutoff := time.Unix(1795708816, 0).UTC()
	for _, tc := range []struct {
		present bool
		cutoff  *time.Time
	}{{true, &cutoff}, {true, nil}, {false, nil}} {
		rows := sqlmock.NewRows([]string{"id", "name", "groups", "email", "owner_id", "reclaim_at"})
		if tc.present {
			rows.AddRow(12, "account", "{7,8}", "account@example.test", 15, tc.cutoff)
		}
		mock.ExpectQuery(`SELECT a.id, a.name, ARRAY`).WithArgs(int64(12), int64(15)).WillReturnRows(rows)
		target, err := store.Lookup401AlertTarget(context.Background(), 12, 15)
		require.NoError(t, err)
		if tc.present {
			require.Equal(t, service.Account401AlertTarget{AccountID: 12, OwnerID: 15, Name: "account", Email: "account@example.test", GroupIDs: []int64{7, 8}, ReclaimAt: tc.cutoff}, target)
		} else {
			require.Zero(t, target)
		}
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRiskStoreBusyAndReadFailure(t *testing.T) {
	for _, kind := range []string{"busy", "read failed"} {
		t.Run(kind, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(kind != "busy"))
			if kind == "read failed" {
				mock.ExpectQuery("SELECT value FROM settings").WillReturnError(errors.New("offline"))
			}
			mock.ExpectRollback()
			called := false
			err = NewAccountRiskStore(db, nil).Update(context.Background(), func(*service.AccountRiskState, service.AccountRiskScheduling) error { called = true; return nil })
			require.Error(t, err)
			require.False(t, called)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAccountRiskStoreStopAndHistoryAreAtomic(t *testing.T) {
	for _, saveFailed := range []bool{false, true} {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
		mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
		mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskActiveProbesSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
		mock.ExpectExec("UPDATE accounts SET schedulable=false").WithArgs(int64(19), sqlmock.AnyArg(), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
		if saveFailed {
			mock.ExpectExec("INSERT INTO settings").WillReturnError(errors.New("disk full"))
			mock.ExpectRollback()
		} else {
			mock.ExpectExec("INSERT INTO settings").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
		}
		err = NewAccountRiskStore(db, nil).Update(context.Background(), func(state *service.AccountRiskState, stop service.AccountRiskScheduling) error {
			ok, err := stop.Stop(7, &service.Account{ID: 19, UpdatedAt: time.Now()})
			require.True(t, ok)
			if err != nil {
				return err
			}
			state.Rules[7] = &service.AccountRiskRule{GroupID: 7, Config: service.DefaultAccountRiskConfig(), Events: []service.AccountRiskEvent{{AccountID: 19, Reason: "test stop"}}}
			return nil
		})
		if saveFailed {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.NoError(t, mock.ExpectationsWereMet())
		db.Close()
	}
}

func TestAccountRiskStoreStaleAccountDoesNotPublishStop(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskActiveProbesSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectExec("UPDATE accounts SET schedulable=false").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	err = NewAccountRiskStore(db, nil).Update(context.Background(), func(_ *service.AccountRiskState, stop service.AccountRiskScheduling) error {
		changed, err := stop.Stop(7, &service.Account{ID: 19})
		require.False(t, changed)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRiskStoreInvalidStateFailsClosed(t *testing.T) {
	for _, raw := range []string{`not json`, `{"rules":{"7":null}}`, `{"rules":{"7":{"group_id":8}}}`} {
		_, err := decodeAccountRiskState(raw)
		require.Error(t, err)
	}
	state, err := decodeAccountRiskState("")
	require.NoError(t, err)
	require.Empty(t, state.Rules)
}

func TestAccountRiskStoreProbe429SettingsRoundTripAndLegacyDefaults(t *testing.T) {
	c := service.DefaultAccountRiskConfig()
	raw, err := json.Marshal(&service.AccountRiskState{Rules: map[int64]*service.AccountRiskRule{7: {GroupID: 7, Config: c}}})
	require.NoError(t, err)
	var legacy map[string]any
	require.NoError(t, json.Unmarshal(raw, &legacy))
	config := legacy["rules"].(map[string]any)["7"].(map[string]any)["config"].(map[string]any)
	delete(config, "probe_429_stop_enabled")
	delete(config, "probe_429_max_retries")
	raw, err = json.Marshal(legacy)
	require.NoError(t, err)
	state, err := decodeAccountRiskState(string(raw))
	require.NoError(t, err)
	require.False(t, state.Rules[7].Config.Probe429StopEnabled)
	require.Equal(t, 3, state.Rules[7].Config.Probe429MaxRetries)
	state.Rules[7].Config.Probe429StopEnabled = true
	state.Rules[7].Config.Probe429MaxRetries = 10
	raw, err = encodeLegacyAccountRiskState(state)
	require.NoError(t, err)
	state, err = decodeAccountRiskState(string(raw))
	require.NoError(t, err)
	require.True(t, state.Rules[7].Config.Probe429StopEnabled)
	require.Equal(t, 10, state.Rules[7].Config.Probe429MaxRetries)
}

func TestAccountRiskStoreScheduledScopeCompatibility(t *testing.T) {
	c := service.DefaultAccountRiskConfig()
	raw, err := json.Marshal(&service.AccountRiskState{Rules: map[int64]*service.AccountRiskRule{7: {GroupID: 7, Config: c}}})
	require.NoError(t, err)
	var legacy map[string]any
	require.NoError(t, json.Unmarshal(raw, &legacy))
	config := legacy["rules"].(map[string]any)["7"].(map[string]any)["config"].(map[string]any)
	delete(config, "probe_enabled")
	delete(config, "probe_scope")
	raw, err = json.Marshal(legacy)
	require.NoError(t, err)
	state, err := decodeAccountRiskState(string(raw))
	require.NoError(t, err)
	require.True(t, state.Rules[7].Config.ProbeEnabled, "legacy single-account schedules remain enabled")
	require.Equal(t, "single", state.Rules[7].Config.ProbeScope)
	for _, enabled := range []bool{false, true} {
		for _, scope := range []string{"single", "all"} {
			state.Rules[7].Config.ProbeEnabled, state.Rules[7].Config.ProbeScope = enabled, scope
			raw, err = encodeLegacyAccountRiskState(state)
			require.NoError(t, err)
			state, err = decodeAccountRiskState(string(raw))
			require.NoError(t, err)
			require.Equal(t, enabled, state.Rules[7].Config.ProbeEnabled)
			require.Equal(t, scope, state.Rules[7].Config.ProbeScope)
		}
	}
	state.Rules[7].Config.ProbeScope = "invalid"
	raw, err = encodeLegacyAccountRiskState(state)
	require.NoError(t, err)
	_, err = decodeAccountRiskState(string(raw))
	require.Error(t, err)
}

func TestAccountRiskStorePauseAndResumeAreAtomic(t *testing.T) {
	for _, action := range []string{"pause", "resume"} {
		for _, outcome := range []string{"commit", "stale", "rollback"} {
			t.Run(action+"/"+outcome, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				require.NoError(t, err)
				defer db.Close()
				mock.ExpectBegin()
				mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
				mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
				mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
				mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskActiveProbesSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
				query := "UPDATE accounts SET schedulable=false,.*jsonb_set.*WHERE id=\\$1 AND updated_at=\\$2.*schedulable=true"
				if action == "resume" {
					query = "UPDATE accounts SET schedulable=true,.*extra=.*WHERE id=\\$1 AND updated_at=\\$2.*schedulable=false.*extra->>'yoshub_risk_capacity_pause'=\\$4"
				}
				rows := int64(1)
				if outcome == "stale" {
					rows = 0
				}
				mock.ExpectExec(query).WithArgs(int64(19), sqlmock.AnyArg(), int64(7), "owned-pause").WillReturnResult(sqlmock.NewResult(0, rows))
				if rows != 0 {
					mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
					if outcome == "rollback" {
						mock.ExpectExec("INSERT INTO settings").WillReturnError(errors.New("disk full"))
						mock.ExpectRollback()
					} else {
						mock.ExpectExec("INSERT INTO settings").WillReturnResult(sqlmock.NewResult(1, 1))
						mock.ExpectCommit()
					}
				} else {
					mock.ExpectCommit()
				}
				err = NewAccountRiskStore(db, nil).Update(context.Background(), func(state *service.AccountRiskState, scheduling service.AccountRiskScheduling) error {
					mutate := scheduling.Pause
					if action == "resume" {
						mutate = scheduling.Resume
					}
					changed, err := mutate(7, &service.Account{ID: 19, UpdatedAt: time.Now()}, "owned-pause")
					require.Equal(t, rows != 0, changed)
					if err != nil {
						return err
					}
					if changed {
						state.Rules[7] = &service.AccountRiskRule{GroupID: 7, Config: service.DefaultAccountRiskConfig()}
					}
					return nil
				})
				if outcome == "rollback" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	}
}

func TestAccountRiskStoreQueueSurvivesLegacyStateRewrite(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	// An old slot only rewrites the legacy document, including when draining.
	legacy, err := encodeLegacyAccountRiskState(&service.AccountRiskState{
		Rules:          map[int64]*service.AccountRiskRule{},
		CapacityPauses: map[int64]*service.AccountRiskCapacityPause{19: {AccountID: 19, GroupID: 7, Token: "owned-pause"}},
	})
	require.NoError(t, err)
	require.NotContains(t, string(legacy), "capacity_pauses")
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(service.AccountRiskSettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(string(legacy)))
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskCapacityPausesSettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"19":{"account_id":19,"group_id":7,"token":"owned-pause"}}`))
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskActiveProbesSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
	state, err := NewAccountRiskStore(db, nil).Read(context.Background())
	require.NoError(t, err)
	require.Equal(t, "owned-pause", state.CapacityPauses[19].Token)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRiskStoreQueueWriteFailureRollsBackAccountPause(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectQuery("SELECT value FROM settings").WithArgs(accountRiskActiveProbesSettingKey).WillReturnRows(sqlmock.NewRows([]string{"value"}))
	mock.ExpectExec("UPDATE accounts SET schedulable=false").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	pause := &service.AccountRiskCapacityPause{AccountID: 19, GroupID: 7, Token: "owned-pause"}
	queue, err := json.Marshal(map[int64]*service.AccountRiskCapacityPause{19: pause})
	require.NoError(t, err)
	mock.ExpectExec("INSERT INTO settings").WithArgs(accountRiskCapacityPausesSettingKey, string(queue)).WillReturnError(errors.New("disk full"))
	mock.ExpectRollback()
	err = NewAccountRiskStore(db, nil).Update(context.Background(), func(state *service.AccountRiskState, scheduling service.AccountRiskScheduling) error {
		changed, err := scheduling.Pause(7, &service.Account{ID: 19}, pause.Token)
		require.True(t, changed)
		if err != nil {
			return err
		}
		state.CapacityPauses = map[int64]*service.AccountRiskCapacityPause{19: pause}
		return nil
	})
	require.ErrorContains(t, err, "disk full")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRiskStoreInvalidQueueFailsClosed(t *testing.T) {
	for _, raw := range []string{`not json`, `{"19":null}`, `{"19":{"account_id":20,"group_id":7,"token":"x"}}`, `{"19":{"account_id":19,"group_id":7}}`} {
		t.Run(raw, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}))
			mock.ExpectQuery("SELECT value FROM settings").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(raw))
			_, err = NewAccountRiskStore(db, nil).Read(context.Background())
			require.Error(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAccountRiskStoreProbe401AndAlertCommitTogether(t *testing.T) {
	for _, tc := range []struct {
		name          string
		matched, fail bool
	}{{"success", true, false}, {"stale", false, false}, {"outbox failure", true, true}, {"settings failure", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			db, m, err := sqlmock.New()
			require.NoError(t, err)
			defer db.Close()
			a := &service.Account{ID: 19, UpdatedAt: time.Now()}
			m.ExpectBegin()
			m.ExpectQuery("SELECT pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
			for _, key := range []string{service.AccountRiskSettingKey, accountRiskCapacityPausesSettingKey, accountRiskActiveProbesSettingKey} {
				m.ExpectQuery("SELECT value FROM settings").WithArgs(key).WillReturnRows(sqlmock.NewRows([]string{"value"}))
			}
			count := int64(0)
			if tc.matched {
				count = 1
			}
			m.ExpectExec("WITH source AS").WithArgs(a.ID, a.UpdatedAt, a.ID, a.UpdatedAt, int64(7), "", nil, "401").WillReturnResult(sqlmock.NewResult(0, count))
			if tc.matched {
				e := m.ExpectExec("INSERT INTO scheduler_outbox")
				if tc.name == "outbox failure" {
					e.WillReturnError(errors.New("unavailable"))
				} else {
					e.WillReturnResult(sqlmock.NewResult(1, 1))
					e = m.ExpectExec("INSERT INTO settings")
					if tc.fail {
						e.WillReturnError(errors.New("unavailable"))
					} else {
						e.WillReturnResult(sqlmock.NewResult(1, 1))
					}
				}
			}
			if tc.fail {
				m.ExpectRollback()
			} else {
				m.ExpectCommit()
			}
			err = NewAccountRiskStore(db, nil).Update(context.Background(), func(state *service.AccountRiskState, scheduling service.AccountRiskScheduling) error {
				changed, err := scheduling.ApplyProbe401(7, a, a, "401", nil)
				if err != nil || !changed {
					return err
				}
				state.Rules[7] = &service.AccountRiskRule{GroupID: 7, Config: service.DefaultAccountRiskConfig(), Events: []service.AccountRiskEvent{{Kind: "probe_401", AccountID: a.ID, Notification: "pending"}}}
				return nil
			})
			if tc.fail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}
