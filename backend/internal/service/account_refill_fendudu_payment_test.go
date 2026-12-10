//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFenduduPaymentFailureEndsManualOrderWithoutRefundOrRepurchase(t *testing.T) {
	s, store, provider, accounts := fenduduHarness(t)
	notifier := &refillNoticeStub{}
	s.notifier = notifier
	store.mutate(t, func(v *accountRefillState) {
		v.Config.Notifications.RefillStarted = true
		v.EncryptedWebhook = "fixture"
	})
	ctx := context.Background()
	require.NoError(t, s.Manual(ctx, fenduduRequest()))
	require.NoError(t, s.run(ctx, false))
	provider.cycle.Status = "pay_failed"
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	v, err := s.View(ctx)
	require.NoError(t, err)
	j := v.Jobs[0]
	require.Equal(t, "failed", j.Status)
	require.Equal(t, "pay_failed", j.SupplierStatus)
	require.NotNil(t, j.FinishedAt)
	require.False(t, j.pending())
	require.True(t, confirmedRefillFailure(j))
	require.False(t, j.BudgetReleased)
	require.False(t, j.ReplacementPending)
	require.Zero(t, v.Evaluation.Pending)
	require.Equal(t, 1, v.Daily.Count)
	require.Contains(t, j.Error, "支付失败")
	require.NotContains(t, j.Error, "等待粉嘟嘟推送")
	require.Len(t, notifier.messages, 2, "one start and one failure notification")
	require.Contains(t, notifier.messages[1], "次数或积分是否退回以号商记录为准")
	require.NotContains(t, notifier.messages[1], "已释放")
	for range 3 {
		restarted := *s
		refillDue(t, store)
		require.NoError(t, restarted.run(ctx, false))
	}
	require.Len(t, notifier.messages, 2)
	require.Equal(t, 1, provider.orders)
	require.Zero(t, accounts.adopt)
}

func TestFenduduPaymentRetryAndTimeoutRemainOriginalOrders(t *testing.T) {
	for _, status := range []string{"pay_retry", "pay_timeout", "paying", "unknown_failure"} {
		t.Run(status, func(t *testing.T) {
			s, store, p, _ := fenduduHarness(t)
			ctx := context.Background()
			require.NoError(t, s.Manual(ctx, fenduduRequest()))
			require.NoError(t, s.run(ctx, false))
			p.cycle.Status = status
			for range 3 {
				refillDue(t, store)
				require.NoError(t, s.run(ctx, false))
			}
			v, err := s.View(ctx)
			require.NoError(t, err)
			require.Equal(t, "processing", v.Jobs[0].Status)
			require.Nil(t, v.Jobs[0].FinishedAt)
			require.False(t, v.Jobs[0].BudgetReleased)
			require.False(t, confirmedRefillFailure(v.Jobs[0]))
			if status == "pay_timeout" || status == "pay_retry" {
				require.NotContains(t, v.Jobs[0].Error, "等待粉嘟嘟推送")
			}
			require.Equal(t, 1, p.orders)
		})
	}
}

func TestFenduduPaymentFailureRejectsPositiveOrConflictingEvidence(t *testing.T) {
	for _, evidence := range []string{"paid_at", "pushed", "pushed_at", "account", "merged_at", "delivery", "previous_paid", "remembered"} {
		t.Run(evidence, func(t *testing.T) {
			s, store, p, accounts := fenduduHarness(t)
			ctx := context.Background()
			require.NoError(t, s.Manual(ctx, fenduduRequest()))
			require.NoError(t, s.run(ctx, false))
			p.cycle.Status = "pay_failed"
			switch evidence {
			case "paid_at":
				p.cycle.PaidAt = time.Now().UTC().Format(time.RFC3339)
			case "pushed":
				p.cycle.Pushed = true
			case "pushed_at":
				p.cycle.PushedAt = time.Now().UTC().Format(time.RFC3339)
			case "account":
				p.cycle.AccountID = "344"
			case "merged_at":
				p.cycle.MergedAt = time.Now().UTC().Format(time.RFC3339)
			case "delivery":
				p.cycle.DeliveryStatus = "ready"
			case "previous_paid":
				store.mutate(t, func(v *accountRefillState) { v.Jobs[0].SupplierStatus = "paid" })
			case "remembered":
				store.mutate(t, func(v *accountRefillState) { v.Jobs[0].FenduduPaymentObserved = true })
			}
			refillDue(t, store)
			require.NoError(t, s.run(ctx, false))
			v, err := s.View(ctx)
			require.NoError(t, err)
			require.Equal(t, "blocked", v.Jobs[0].Status)
			require.True(t, v.Jobs[0].FenduduPaymentObserved)
			require.False(t, confirmedRefillFailure(v.Jobs[0]))
			require.False(t, v.Jobs[0].BudgetReleased)
			require.False(t, v.Jobs[0].ReplacementPending)
			// A later sparse response and a manual original-task retry must not
			// erase the positive evidence persisted before the process restarted.
			p.cycle.Pushed, p.cycle.PaidAt, p.cycle.PushedAt, p.cycle.MergedAt, p.cycle.AccountID, p.cycle.DeliveryStatus = false, "", "", "", "", ""
			store.mutate(t, func(v *accountRefillState) { v.Jobs[0].Status = "processing" })
			restarted := *s
			refillDue(t, store)
			require.NoError(t, restarted.run(ctx, false))
			v, err = restarted.View(ctx)
			require.NoError(t, err)
			require.Equal(t, "blocked", v.Jobs[0].Status)
			require.Equal(t, 1, p.orders)
			require.Zero(t, accounts.adopt)
		})
	}
}

func TestFenduduPaymentFailureRecoveryWithoutPushedAccount(t *testing.T) {
	s, store, p, _ := fenduduHarness(t)
	p.orderError = errors.New("lost receipt")
	ctx := context.Background()
	require.NoError(t, s.Manual(ctx, fenduduRequest()))
	require.NoError(t, s.run(ctx, false))
	p.cycle.Status = "pay_failed"
	s.fendudu = &fenduduRecoveryProvider{fenduduTestProvider: p, pages: map[string]*fenduduCyclePage{
		"": {Success: true, Items: []fenduduCycle{*p.cycle}},
	}}
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	v, err := s.View(ctx)
	require.NoError(t, err)
	require.Equal(t, "rvc_fixture", v.Jobs[0].SupplierID)
	require.Equal(t, "failed", v.Jobs[0].Status)
	require.False(t, v.Jobs[0].BudgetReleased)
	require.Equal(t, 1, p.orders)
}

func TestFenduduPaymentFailureReplacementRespectsExistingLimits(t *testing.T) {
	for _, guard := range []string{"disabled", "monitor_off", "push_off", "daily_limit", "healthy", "immediate_off", "already_replaced"} {
		t.Run(guard, func(t *testing.T) {
			s, store, p, accounts := fenduduHarness(t)
			s.fendudu = uniqueRefillFendudu{p}
			store.mutate(t, func(v *accountRefillState) {
				v.Config.Enabled, v.Config.MonitorEnabled = true, true
				v.Config.PrimaryProvider, v.Config.Plan = refillProviderFendudu, "pro20x"
				v.Config.MinReady, v.Config.MaxReady, v.Config.MaxInFlight = 1, 1, 1
				v.Config.CooldownSeconds = 3600
			})
			ctx := context.Background()
			require.NoError(t, s.run(ctx, false))
			require.Equal(t, 1, p.orders)
			p.cycle.Status = "pay_failed"
			refillDue(t, store)
			store.mutate(t, func(v *accountRefillState) {
				switch guard {
				case "disabled":
					v.Config.Enabled = false
				case "monitor_off":
					v.Config.MonitorEnabled = false
				case "push_off":
					v.Config.PushEnabled = false
				case "daily_limit":
					v.Config.DailyMaxCount = 1
				case "immediate_off":
					enabled := false
					v.Config.ImmediateFailureRetry = &enabled
					v.LastSubmitAt = time.Now()
				case "already_replaced":
					v.Jobs = append(v.Jobs, AccountRefillJob{ID: "existing-replacement", Status: "processing", SupplierID: "existing-supplier", TimeoutRetryOf: v.Jobs[0].ID, CreatedAt: time.Now(), NextAttemptAt: time.Now().Add(time.Hour), Concurrency: 60, GroupID: 2, DeliveryGroupIDs: []int64{2}})
				}
			})
			if guard == "healthy" {
				accounts.accounts = []Account{refillTestAccount(time.Now().Add(3 * time.Hour))}
			}
			require.NoError(t, s.run(ctx, false))
			v, err := s.View(ctx)
			require.NoError(t, err)
			require.Equal(t, "failed", v.Jobs[0].Status)
			require.False(t, v.Jobs[0].BudgetReleased)
			require.Empty(t, v.Jobs[0].ReplacementJobID)
			if guard == "already_replaced" {
				require.False(t, v.Jobs[0].ReplacementPending)
			}
			require.Equal(t, 1, p.orders)
		})
	}
}

func TestFenduduCycleDecodesPaymentEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		_, _ = w.Write([]byte(`{"success":true,"cycle":{"id":"rvc_a","status":"pay_failed","paid_at":"2026-12-11T00:00:00Z","delivery_status":"pending_payment"}}`))
	}))
	defer server.Close()
	p := newHTTPFenduduProvider()
	p.base = server.URL
	c, err := p.Cycle(context.Background(), "fixture", "rvc_a")
	require.NoError(t, err)
	require.NotEmpty(t, c.PaidAt)
	require.True(t, fenduduPaymentObserved(c, AccountRefillJob{}))
	raw, err := json.Marshal(AccountRefillJob{FenduduPaymentObserved: true})
	require.NoError(t, err)
	var restored AccountRefillJob
	require.NoError(t, json.Unmarshal(raw, &restored))
	require.True(t, restored.FenduduPaymentObserved)
}

func TestFenduduMissingHistoricalPaymentFailureCannotFundRepurchase(t *testing.T) {
	for _, mode := range []string{"manual", "daily", "automatic", "unknown_status", "payment_seen", "account", "ready", "lease", "http_error", "unauthorized", "contradictory_id"} {
		t.Run(mode, func(t *testing.T) {
			s, store, original, _ := fenduduHarness(t)
			ctx := context.Background()
			require.NoError(t, s.Manual(ctx, fenduduRequest()))
			require.NoError(t, s.run(ctx, false))
			store.mutate(t, func(v *accountRefillState) {
				j := &v.Jobs[0]
				j.SupplierStatus = "pay_failed"
				switch mode {
				case "daily":
					j.ManualRequestID, j.Reason, j.DailyBatchID = "", "每日定时", "daily"
				case "automatic":
					j.ManualRequestID, j.Reason = "", "健康储备不足"
				case "unknown_status":
					j.SupplierStatus = "paying"
				case "payment_seen":
					j.FenduduPaymentObserved = true
				case "account":
					j.AccountID = 344
				case "ready":
					j.ResultReady = true
				case "lease":
					at := time.Now().Add(time.Hour).Unix()
					j.SupplierExpiresAt = &at
				}
			})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method, "historical failure must never buy again")
				if r.URL.Path == "/products" {
					_, _ = w.Write([]byte(`{"success":true,"products":[{"product":"pro20x","available_now":5}]}`))
					return
				}
				require.Equal(t, "/cycle-detail", r.URL.Path)
				require.Equal(t, "rvc_fixture", r.URL.Query().Get("id"))
				switch mode {
				case "http_error":
					w.WriteHeader(503)
				case "unauthorized":
					_, _ = w.Write([]byte(`{"success":false,"error":"未授权"}`))
				case "contradictory_id":
					_, _ = w.Write([]byte(`{"success":false,"error":"批次不存在","cycle":{"id":"another"}}`))
				default:
					_, _ = w.Write([]byte(`{"success":false,"error":"批次不存在"}`))
				}
			}))
			defer server.Close()
			provider := newHTTPFenduduProvider()
			provider.base, s.fendudu = server.URL, provider
			for range 2 {
				refillDue(t, store)
				require.NoError(t, s.run(ctx, false))
			}
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Len(t, state.Jobs, 1)
			j := state.Jobs[0]
			if mode == "manual" || mode == "daily" {
				require.Equal(t, "failed", j.Status)
				require.Contains(t, j.Error, "此前号商已确认支付失败")
				require.NotNil(t, j.FinishedAt)
			} else {
				require.Equal(t, "processing", j.Status)
				require.Nil(t, j.FinishedAt)
			}
			require.False(t, j.BudgetReleased)
			require.False(t, j.ReplacementPending)
			require.Empty(t, j.ReplacementJobID)
			require.Equal(t, 1, original.orders)
		})
	}
}
