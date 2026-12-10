//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type muzeReloginTestProvider struct {
	*muzeTestProvider
	calls         int
	err           error
	delay         time.Duration
	failAfterPost bool
}

func (p *muzeReloginTestProvider) Relogin(_ context.Context, token, id string) error {
	state, err := decodeAccountRefillState(p.store.raw)
	require.NoError(p.t, err)
	require.Equal(p.t, p.calls+1, state.Jobs[0].MuzeReloginAttempts)
	require.NotNil(p.t, state.Jobs[0].MuzeReloginLastAt)
	require.True(p.t, state.Jobs[0].NextAttemptAt.After(time.Now()))
	require.Equal(p.t, state.Jobs[0].SupplierID, id)
	p.calls++
	time.Sleep(p.delay)
	p.store.failSave = p.failAfterPost
	return p.err
}

func muzeReloginHarness(t *testing.T, seconds int) (*AccountRefillService, *refillTestStore, *muzeReloginTestProvider, *muzeTestAdmin) {
	s, store, base, accounts := muzeHarness(t)
	store.mutate(t, func(v *accountRefillState) { v.Config.CheckSeconds = seconds })
	require.NoError(t, s.Manual(context.Background(), muzeRequest()))
	require.NoError(t, s.run(context.Background(), false))
	store.mutate(t, func(v *accountRefillState) { v.Config.MonitorEnabled = true })
	base.cycle.Status, base.cycle.PushStatus, base.cycle.RefundPhase = "loginFailed", "failed", "none"
	base.cycle.RechargeComplete, base.cycle.PushLoginFailed = true, true
	base.cycle.RefundDueAt = time.Now().Add(time.Hour).Format(time.RFC3339)
	p := &muzeReloginTestProvider{muzeTestProvider: base}
	s.muze = p
	return s, store, p, accounts
}

func TestMuzeReloginUsesConfiguredIntervalAndSurvivesRestart(t *testing.T) {
	for _, seconds := range []int{5, 45, 180} {
		t.Run(time.Duration(seconds).String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Sub(time.Now()))
				s, store, p, accounts := muzeReloginHarness(t, seconds)
				interval := time.Duration(seconds) * time.Second
				original, err := decodeAccountRefillState(store.raw)
				require.NoError(t, err)
				for i := 0; i < 4; i++ {
					time.Sleep(interval - time.Nanosecond)
					require.NoError(t, s.run(context.Background(), false))
					require.Equal(t, min(i, 3), p.calls)
					time.Sleep(time.Nanosecond)
					require.NoError(t, s.run(context.Background(), false))
					require.Equal(t, min(i+1, 3), p.calls)
					state, err := decodeAccountRefillState(store.raw)
					require.NoError(t, err)
					require.Equal(t, original.Jobs[0].CreatedAt, state.Jobs[0].CreatedAt)
					require.Equal(t, original.Jobs[0].SubmissionStartedAt, state.Jobs[0].SubmissionStartedAt)
					restarted := *s
					s = &restarted
				}
				require.Equal(t, 1, p.orders, "relogin must not purchase another account")
				p.cycle.Pushed, p.cycle.PushStatus, p.cycle.Status = true, "pushed", "using"
				p.cycle.AccountID, p.cycle.Email = "344", "fixture@example.test"
				accounts.accounts = []Account{{ID: 344, CreatedAt: time.Now(), Platform: PlatformOpenAI, Type: AccountTypeOAuth,
					Credentials: map[string]any{"email": "fixture@example.test", "access_token": "fixture", "refresh_token": "refresh"}, Extra: map[string]any{}}}
				time.Sleep(interval)
				require.NoError(t, s.run(context.Background(), false))
				state, err := decodeAccountRefillState(store.raw)
				require.NoError(t, err)
				require.Equal(t, "imported", state.Jobs[0].Status)
				require.Equal(t, 3, p.calls)
			})
		})
	}
}

func TestMuzeReloginExcludesIneligibleOrdersAndPreservesTimeout(t *testing.T) {
	for _, scenario := range []string{"logging", "retrying", "pushing", "purchase failure", "ambiguous push failure", "missing recharge", "refund", "expired", "delivered", "already imported", "monitor paused", "push paused", "stopped", "wrong order", "wrong connection"} {
		t.Run(scenario, func(t *testing.T) {
			s, store, p, _ := muzeReloginHarness(t, 5)
			store.mutate(t, func(v *accountRefillState) {
				v.Jobs[0].CreatedAt = time.Now().Add(-30 * time.Minute)
				switch scenario {
				case "logging":
					p.cycle.Status, p.cycle.PushStatus = "logging", "pushing"
				case "retrying":
					p.cycle.PushStatus = "retrying"
				case "pushing":
					p.cycle.PushStatus = "pushing"
				case "purchase failure":
					p.cycle.Status = "failed"
				case "ambiguous push failure":
					p.cycle.Status, p.cycle.PushLoginFailed = "pushing", false
				case "missing recharge":
					p.cycle.RechargeComplete = false
				case "refund":
					p.cycle.RefundPhase = "pending"
				case "expired":
					p.cycle.RefundDueAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
				case "delivered":
					p.cycle.PushedAt = time.Now().Format(time.RFC3339)
				case "already imported":
					v.Jobs[0].AccountID = 344
				case "monitor paused":
					v.Config.MonitorEnabled = false
				case "push paused":
					v.Config.PushEnabled = false
				case "stopped":
					v.Jobs[0].Status = "dismissed"
				case "wrong order":
					p.cycle.ID = "other-order"
				case "wrong connection":
					p.cycle.PushConfigID = "other-connection"
				}
			})
			refillDue(t, store)
			require.NoError(t, s.run(context.Background(), false))
			require.Zero(t, p.calls)
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			if scenario == "logging" {
				require.Equal(t, "processing", state.Jobs[0].Status)
				require.True(t, refillJobTimedOut(state.Config, state.Jobs[0], time.Now()), "normal timeout still applies")
			}
		})
	}
}

func TestMuzeReloginWriteAheadAndLostReceipt(t *testing.T) {
	for _, scenario := range []string{"before post", "after post", "lost response", "conflict", "forbidden", "rate limit"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Sub(time.Now()))
				s, store, p, _ := muzeReloginHarness(t, 5)
				state, err := decodeAccountRefillState(store.raw)
				require.NoError(t, err)
				time.Sleep(5 * time.Second)
				wantDelay := 5 * time.Second
				switch scenario {
				case "before post":
					store.failSave = true
				case "after post":
					p.failAfterPost = true
					wantDelay = 25 * time.Second
				case "lost response":
					p.err, p.delay = context.DeadlineExceeded, 25*time.Second
				case "conflict":
					p.err = &refillProviderError{code: 409}
				case "forbidden":
					p.err = &refillProviderError{code: 403}
					wantDelay = 5 * time.Minute
				case "rate limit":
					p.err = &refillProviderError{code: 429, retryAfter: 90 * time.Second}
					wantDelay = 90 * time.Second
				}
				persist := func() error {
					if store.failSave {
						return errors.New("storage unavailable")
					}
					return s.saveRefillRuntime(&state, func(raw string) error { store.raw = raw; return nil })
				}
				err = s.advanceMuzeJob(context.Background(), &state, &state.Jobs[0], time.Now(), persist)
				if scenario == "before post" || scenario == "after post" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				if scenario == "before post" {
					require.Zero(t, p.calls)
					return
				}
				require.Equal(t, 1, p.calls)
				saved, err := decodeAccountRefillState(store.raw)
				require.NoError(t, err)
				require.Equal(t, 1, saved.Jobs[0].MuzeReloginAttempts)
				require.WithinDuration(t, time.Now().Add(wantDelay), saved.Jobs[0].NextAttemptAt, 0)
				store.failSave, p.failAfterPost, p.err, p.delay = false, false, nil, 0
				restarted := *s
				time.Sleep(wantDelay - time.Nanosecond)
				require.NoError(t, restarted.run(context.Background(), false))
				require.Equal(t, 1, p.calls)
				time.Sleep(time.Nanosecond)
				require.NoError(t, restarted.run(context.Background(), false))
				if scenario == "forbidden" {
					require.Equal(t, 1, p.calls)
				} else {
					require.Equal(t, 2, p.calls)
				}
				require.Equal(t, 1, p.orders)
			})
		})
	}
}

func TestMuzeHTTPReloginAndLoginFailureProjection(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer "+muzeFixtureToken, r.Header.Get("Authorization"))
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"order":{"id":"order-1","displayStage":"loginFailed","pushStatus":"failed","pushLoginFailed":true,"rechargeComplete":true,"refundPhase":"none"}}`)
			return
		}
		require.Equal(t, "/orders/order-1/relogin", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Empty(t, body)
		posts++
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	p := newHTTPMuzeProvider()
	p.base = srv.URL
	c, err := p.Cycle(context.Background(), muzeFixtureToken, "order-1")
	require.NoError(t, err)
	require.True(t, c.loginFailed())
	require.True(t, c.PushLoginFailed)
	require.NoError(t, p.Relogin(context.Background(), muzeFixtureToken, c.ID))
	require.Error(t, p.Relogin(context.Background(), muzeFixtureToken, "../orders"))
	require.Equal(t, 1, posts)
}
