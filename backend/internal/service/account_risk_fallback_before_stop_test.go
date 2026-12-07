//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func riskFallbackStopHarness(t *testing.T) (*AccountRiskService, *riskTestStore, *riskTestAccounts, time.Time) {
	t.Helper()
	s, store, accounts, _, now := riskHarness()
	store.state.Rules[7].Config.APIFallback = &AccountRiskAPIFallbackConfig{Enabled: true, AccountID: 99}
	accounts.pool = []Account{accounts.pool[0], {ID: 99, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, GroupIDs: []int64{7}}}
	s.counter429 = &risk429TestCounter{}
	return s, store, accounts, now
}

func TestRiskFallbackBeforeCustomHTTPAndStreamErrors(t *testing.T) {
	for _, transport := range []string{"http", "stream"} {
		t.Run(transport, func(t *testing.T) {
			s, store, accounts, _ := riskFallbackStopHarness(t)
			c := &store.state.Rules[7].Config
			c.CustomErrorEnabled, c.CustomErrorThreshold = true, 1
			c.CustomErrorRules = []AccountRiskErrorMatch{{Status: 503, Keyword: "overloaded"}}
			gw := &OpenAIGatewayService{accountRisk: s}
			a := accounts.pool[0]
			var order []string
			store.beforeChange = func(kind string, _ int64) {
				order = append(order, kind)
				if kind == "stop" {
					require.True(t, accounts.pool[1].Schedulable)
				}
			}
			for i := 0; i < 2; i++ {
				if transport == "http" {
					resp := newJSONResponse(503, `{"error":{"message":"overloaded"}}`)
					gw.observeRiskHTTP(context.Background(), &a, resp)
					_, err := io.ReadAll(resp.Body)
					require.NoError(t, err)
					require.NoError(t, resp.Body.Close())
				} else {
					gw.customRiskStream(context.Background(), &a)([]byte(`{"type":"error","status":503,"error":{"message":"overloaded"}}`))
				}
				if i == 0 {
					require.Empty(t, order)
				}
			}
			require.Equal(t, []string{"fallback", "stop"}, order)
			require.False(t, accounts.pool[0].Schedulable)
			require.Equal(t, "custom_error", store.state.Rules[7].Events[0].Kind)
			require.NoError(t, s.reconcileAPIFallbacks(context.Background(), time.Now()))
			require.True(t, accounts.pool[1].Schedulable)
			accounts.pool[0].Schedulable = true
			require.NoError(t, s.reconcileAPIFallbacks(context.Background(), time.Now()))
			require.False(t, accounts.pool[1].Schedulable, "recovery still closes the managed fallback")
		})
	}
}

func TestRiskFallbackBeforeEveryStoppingPath(t *testing.T) {
	for _, kind := range []string{"429", "model mismatch", "probe mismatch", "probe 401", "probe cooldown", "capacity pause"} {
		t.Run(kind, func(t *testing.T) {
			s, store, accounts, now := riskFallbackStopHarness(t)
			c := &store.state.Rules[7].Config
			var changes []string
			store.beforeChange = func(kind string, _ int64) {
				changes = append(changes, kind)
				if kind != "fallback" {
					require.True(t, accounts.pool[1].Schedulable)
				}
			}
			switch kind {
			case "429":
				c.RateLimit429Enabled, c.RateLimit429Threshold = true, 1
				a := accounts.pool[0]
				_, err := s.Handle429(context.Background(), &a, "one", now)
				require.NoError(t, err)
				stopped, err := s.Handle429(context.Background(), &a, "two", now)
				require.NoError(t, err)
				require.True(t, stopped)
			case "model mismatch":
				c.ModelMismatchAction = "stop"
				require.NoError(t, s.HandleModelMismatch(context.Background(), 7, &accounts.pool[0], "gpt-5", "gpt-4", now))
			case "probe mismatch", "probe 401", "probe cooldown":
				c.ProbeNotifyOnly = false
				c.Probe401Enabled = true
				accounts.pool[0].Credentials = map[string]any{"refresh_token": "test-refresh"}
				fallback := accounts.pool[1]
				job := riskDueJob(t, s, accounts, now)
				accounts.pool = append(accounts.pool, fallback)
				result := AccountRiskProbeResult{Completed: true, Text: "unexpected"}
				if kind != "probe mismatch" {
					failure := credential401Revoked
					if kind == "probe cooldown" {
						failure = credential401Refreshable
					}
					result = AccountRiskProbeResult{UpstreamStatus: http.StatusUnauthorized, auth401: &riskProbe401Evidence{ownerID: job.account.ID, identity: riskModelAccountIdentity(&job.account), failure: failure}}
				}
				require.NoError(t, s.finishProbe(context.Background(), job, result, nil, now.Add(time.Second)))
			case "capacity pause":
				// An API peer may serve as the load witness, but is not a healthy OAuth account.
				peer := accounts.pool[0]
				peer.ID, peer.Priority = 2, 2
				peer.Type = AccountTypeAPIKey
				accounts.pool = append(accounts.pool, peer)
				for i := 0; i <= c.SustainSeconds; i++ {
					_, err := s.tick(context.Background(), now.Add(time.Duration(i)*time.Second))
					require.NoError(t, err)
				}
			}
			if kind == "probe cooldown" {
				require.Empty(t, changes, "refreshable OAuth 401 must not pause or activate fallback")
				require.True(t, accounts.pool[0].Schedulable)
			} else {
				require.Len(t, changes, 2)
				require.Equal(t, "fallback", changes[0])
			}
		})
	}
}

type riskUncommittedPool struct {
	*riskTestAccounts
	snapshot []Account
}

func (a riskUncommittedPool) ListByGroup(context.Context, int64) ([]Account, error) {
	return a.snapshot, nil
}

func TestRiskFallbackBeforeBatchStopsAndSharedGroups(t *testing.T) {
	s, store, accounts, now := riskFallbackStopHarness(t)
	peer := accounts.pool[0]
	peer.ID = 2
	for i := range accounts.pool {
		accounts.pool[i].GroupIDs = []int64{7, 8}
	}
	peer.GroupIDs = []int64{7, 8}
	accounts.pool = append(accounts.pool, peer)
	store.state.Rules[8] = &AccountRiskRule{GroupID: 8, Config: store.state.Rules[7].Config}
	s.accounts = riskUncommittedPool{accounts, append([]Account(nil), accounts.pool...)}
	var changes []string
	store.beforeChange = func(kind string, _ int64) { changes = append(changes, kind) }
	require.NoError(t, store.Update(context.Background(), func(state *AccountRiskState, tx AccountRiskScheduling) error {
		tx = s.fallbackBeforeRiskStop(context.Background(), state, tx, now)
		_, err := tx.Stop(7, &accounts.pool[0])
		if err != nil {
			return err
		}
		require.False(t, accounts.pool[1].Schedulable, "one healthy account remains")
		_, err = tx.Stop(7, &peer)
		return err
	}))
	require.Equal(t, []string{"stop", "fallback", "stop"}, changes)
	for _, id := range []int64{7, 8} {
		require.Equal(t, "active", store.state.Rules[id].APIFallback.State)
		require.Zero(t, store.state.Rules[id].APIFallback.Healthy)
	}
}

func TestRiskFallbackFailureDefersStopWithoutOverridingRestrictions(t *testing.T) {
	for _, kind := range []string{"missing", "paused", "cooldown", "wrong group", "CAS failure", "read failure"} {
		t.Run(kind, func(t *testing.T) {
			s, store, accounts, now := riskFallbackStopHarness(t)
			a := accounts.pool[0]
			switch kind {
			case "missing":
				accounts.pool = accounts.pool[:1]
			case "paused":
				store.state.APIFallbackLeases = map[int64]AccountRiskAPIFallbackLease{99: {Token: "manual-pause", Paused: true}}
			case "cooldown":
				until := now.Add(time.Minute)
				accounts.pool[1].TempUnschedulableUntil = &until
			case "wrong group":
				accounts.pool[1].GroupIDs = []int64{8}
			case "CAS failure":
				store.cas = false
			case "read failure":
				accounts.err = errors.New("unavailable")
			}
			err := store.Update(context.Background(), func(state *AccountRiskState, tx AccountRiskScheduling) error {
				_, err := s.fallbackBeforeRiskStop(context.Background(), state, tx, now).Stop(7, &a)
				return err
			})
			require.Error(t, err)
			require.Empty(t, store.stopped)
			require.True(t, accounts.pool[0].Schedulable)
		})
	}
}

func TestRiskFallbackNotifyOnlyDoesNotActivate(t *testing.T) {
	s, store, accounts, now := riskFallbackStopHarness(t)
	store.state.Rules[7].Config.ModelMismatchAction = "notify_only"
	require.NoError(t, s.HandleModelMismatch(context.Background(), 7, &accounts.pool[0], "gpt-5", "gpt-4", now))
	require.Empty(t, store.stopped)
	require.False(t, accounts.pool[1].Schedulable)
}
