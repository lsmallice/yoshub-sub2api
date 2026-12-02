package smartws

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func admissionTestPool(t *testing.T) *Pool {
	c := defaultPoolConfig()
	c.wait, c.coldWait = time.Second, 200*time.Millisecond
	p := newPool(c)
	t.Cleanup(p.Close)
	return p
}

func TestColdAdmissionWaitsForTemporaryHandshakeCapacity(t *testing.T) {
	for _, reason := range []string{"dial_concurrency_limited", "dial_rate_limited"} {
		t.Run(reason, func(t *testing.T) {
			p := admissionTestPool(t)
			now := time.Now()
			p.dials["a"] = &dialState{tokens: 0, refilled: now, used: now}
			if reason == "dial_concurrency_limited" {
				p.dials["a"].inFlight = 2
			}
			l := newLease()
			done := make(chan *dialPermit, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			go func() { _, permit, _ := p.acquire(ctx, "cold", "cap", "a", true, l); done <- permit }()
			require.Eventually(t, func() bool { return p.Stats()["waiting"] == 1 }, time.Second, time.Millisecond)
			p.mu.Lock()
			p.dials["a"].inFlight = 0
			p.dials["a"].tokens = 2
			p.signalLocked()
			p.mu.Unlock()
			require.NotNil(t, <-done)
			require.True(t, l.admission.Cold)
			require.Equal(t, "dial_admitted", l.admission.Reason)
			require.Equal(t, reason, l.admission.WaitReason)
			require.Positive(t, l.admission.Wait)
			require.Zero(t, p.Stats()["waiting_bytes"])
			require.EqualValues(t, 1, p.Stats()["cold_wait_started"])
		})
	}
}

func TestColdAdmissionSkipsConcreteFailures(t *testing.T) {
	for _, reason := range []string{"unsupported_cached", "dial_backoff", "dial_half_open_busy", "account_capacity_full", "disabled"} {
		t.Run(reason, func(t *testing.T) {
			p := admissionTestPool(t)
			now := time.Now()
			switch reason {
			case "unsupported_cached":
				p.negative["cap"] = now.Add(time.Minute)
			case "dial_backoff":
				p.dials["a"] = &dialState{blockedUntil: now.Add(50 * time.Millisecond), failures: 1}
			case "dial_half_open_busy":
				p.dials["a"] = &dialState{probing: true, failures: 1}
			case "account_capacity_full":
				p.accounts["a"] = &accountState{opening: p.config.perAccount, used: now}
			case "disabled":
				p.config.coldWait = 0
				p.dials["a"] = &dialState{inFlight: 2}
			}
			l := newLease()
			c, permit, err := p.acquire(context.Background(), "cold", "cap", "a", true, l)
			require.NoError(t, err)
			require.Nil(t, c)
			require.Nil(t, permit)
			require.Zero(t, l.admission.Wait)
			require.Zero(t, p.Stats()["waiting"])
			if reason != "disabled" {
				require.Equal(t, reason, l.admission.Reason)
			}
		})
	}
}

func TestColdTimeoutDoesNotDispatchOrConsumeHTTPBody(t *testing.T) {
	p := admissionTestPool(t)
	p.config.coldWait = 30 * time.Millisecond
	body := `{"model":"test","input":"hello","stream":true}`
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:1/responses", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer local-test")
	account := accountAdmissionKey(req.URL, req.Header)
	p.dials[account] = &dialState{inFlight: 2, used: time.Now()}
	dispatched, calls := false, 0
	_, handled, err := p.TryWithOptions(req, "", "scope", Options{AllowTarget: true,
		OnDispatch: func() { dispatched = true },
		OnFallback: func(info FallbackInfo) {
			calls++
			require.Equal(t, "wait_timeout", info.Reason)
			require.Equal(t, "dial_concurrency_limited", info.WaitReason)
			require.GreaterOrEqual(t, info.Wait, 20*time.Millisecond)
			require.True(t, info.Cold)
			require.Zero(t, p.Stats()["waiting"], "observer must run outside the lock, after queue cleanup")
		},
	})
	require.NoError(t, err)
	require.False(t, handled)
	require.False(t, dispatched)
	require.Equal(t, 1, calls)
	data, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(data))
	require.Zero(t, p.Stats()["connecting"])
	require.Zero(t, p.Stats()["waiting_bytes"])
}

func TestColdWaitDeadlineCannotBecomeWarmDeadline(t *testing.T) {
	p := admissionTestPool(t)
	p.config.coldWait = 60 * time.Millisecond
	p.dials["a"] = &dialState{inFlight: 2, used: time.Now()}
	l := newLease()
	done := make(chan struct{})
	go func() { _, _, _ = p.acquire(context.Background(), "cold", "cap", "a", true, l); close(done) }()
	require.Eventually(t, func() bool { return p.Stats()["waiting"] == 1 }, time.Second, time.Millisecond)
	p.mu.Lock()
	p.openingKeys["cold"] = 1
	p.signalLocked()
	p.mu.Unlock()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cold deadline expanded to the warm wait budget")
	}
	require.Equal(t, "wait_timeout", l.admission.Reason)
	require.True(t, l.admission.Cold)
}

func TestColdQueuePreservesFIFOAndCancellation(t *testing.T) {
	p := admissionTestPool(t)
	p.config.coldWait = time.Second
	p.dials["a"] = &dialState{inFlight: 2, used: time.Now()}
	first, second := newLease(), newLease()
	first.requestBytes, second.requestBytes = 100, 200
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneFirst, doneSecond := make(chan *dialPermit, 1), make(chan error, 1)
	go func() { _, permit, _ := p.acquire(ctx, "first", "cap", "a", true, first); doneFirst <- permit }()
	require.Eventually(t, func() bool { return p.Stats()["waiting"] == 1 }, time.Second, time.Millisecond)
	go func() { _, _, err := p.acquire(ctx, "second", "cap", "a", true, second); doneSecond <- err }()
	require.Eventually(t, func() bool { return p.Stats()["waiting"] == 2 }, time.Second, time.Millisecond)
	p.mu.Lock()
	p.dials["a"].inFlight = 0
	p.dials["a"].tokens = 1
	p.dials["a"].refilled = time.Now()
	p.signalLocked()
	p.mu.Unlock()
	require.NotNil(t, <-doneFirst)
	cancel()
	require.ErrorIs(t, <-doneSecond, context.Canceled)
	require.Zero(t, p.Stats()["waiting"])
	require.Zero(t, p.Stats()["waiting_bytes"])
	require.EqualValues(t, 1, p.Stats()["wait_cancelled"])
}

func TestWarmAndRecentHTTPErrorKeepNormalWaitBudget(t *testing.T) {
	for _, recentError := range []bool{false, true} {
		p := admissionTestPool(t)
		p.config.coldWait, p.config.wait = time.Millisecond, 40*time.Millisecond
		now := time.Now()
		p.dials["a"] = &dialState{inFlight: 2, used: now}
		if recentError {
			p.dials["a"].httpErrorUntil = now.Add(time.Minute)
		} else {
			p.openingKeys["key"] = 1
		}
		l := newLease()
		_, _, err := p.acquire(context.Background(), "key", "cap", "a", true, l)
		require.NoError(t, err)
		require.False(t, l.admission.Cold)
		require.Equal(t, "wait_timeout", l.admission.Reason)
		require.GreaterOrEqual(t, l.admission.Wait, 30*time.Millisecond)
	}
}
