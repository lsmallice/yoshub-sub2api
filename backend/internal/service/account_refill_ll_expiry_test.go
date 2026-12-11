//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
	"github.com/stretchr/testify/require"
)

type llIPv6Accounts struct{ *llAccounts }

func (a *llIPv6Accounts) CreateAccountWithProxySelection(ctx context.Context, in *CreateAccountInput) (*Account, error) {
	return (&refillIPv6Accounts{refillTestAccounts: a.refillTestAccounts, mode: "ovh_ipv6"}).CreateAccountWithProxySelection(ctx, in)
}

func TestLLRefillLeaseDistinguishesNonLimitedFromUnknown(t *testing.T) {
	for _, tc := range []struct {
		name       string
		timing     string
		nonLimited bool
		hasLease   bool
	}{
		{"confirmed non-limited", `{"limited_account":false,"expires_at":null,"validity_minutes":120,"receipt":{"estimated_until":2000000000}}`, true, false},
		{"absent flag", `{"expires_at":null,"estimated_until":2000000000}`, false, false},
		{"null flag", `{"limited_account":null,"expires_at":null}`, false, false},
		{"limited with missing deadline", `{"limited_account":true,"expires_at":null}`, false, false},
		{"limited", `{"limited_account":true,"expires_at":2000000000}`, false, true},
		{"contradictory non-limited", `{"limited_account":false,"expires_at":2000000000}`, false, false},
		{"invalid deadline", `{"limited_account":false,"expires_at":0}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order llOrder
			require.NoError(t, json.Unmarshal([]byte(`{"timing":`+tc.timing+`}`), &order))
			require.Equal(t, tc.nonLimited, order.nonLimited())
			require.Equal(t, tc.hasLease, order.lease() != nil)
		})
	}
}

func TestLLRefillReceiptEstimateImportUsesSavedPolicyAndRecovers(t *testing.T) {
	for _, mode := range []string{"rental", "fixed", "health_duration"} {
		t.Run(mode, func(t *testing.T) {
			s, store, p, a := llHarness(t)
			s.admin = &llIPv6Accounts{a}
			s.proxies = &refillIPv6Proxies{status: ovhipv6.Status{Configured: true, Available: true}}
			a.selectedProxyID = 74
			fixed := time.Now().Add(50 * time.Minute).Unix()
			store.mutate(t, func(v *accountRefillState) {
				v.Config.ImportConcurrency = 150
				v.Config.Delivery.ProxyMode = "ovh_ipv6"
				v.Config.Delivery.WSMode = "ctx_pool"
				v.Config.Delivery.ExpiryMode = mode
				v.Config.Delivery.FixedExpiresAt = &fixed
				v.Config.Delivery.HealthDurationMinutes = 75
				v.Config.ImportExpiryGraceMinutes = 40
				v.Config.Delivery.NameTemplate = "LL {name} {expire_time}"
			})
			require.NoError(t, s.Manual(context.Background(), llRequest()))
			require.NoError(t, s.run(context.Background(), false))
			p.order.Status, p.nonLimited = "completed", true
			p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
			a.failAfterCreate = true
			started := time.Now()
			refillDue(t, store)
			require.NoError(t, s.run(context.Background(), false))
			require.Len(t, a.accounts, 1)
			deadline := a.accounts[0].ExpiresAt
			a.failAfterCreate = false
			refillDue(t, store)
			require.NoError(t, s.run(context.Background(), false))
			j := llState(t, store).Jobs[0]
			require.Equal(t, "imported", j.Status)
			require.Equal(t, p.lease, *j.LLReceiptExpiresAt)
			require.Nil(t, j.SupplierExpiresAt)
			require.Equal(t, int64(1), j.AppliedDeliveryVersion)
			require.False(t, j.BudgetReleased)
			require.Equal(t, 1, a.creates)
			require.Len(t, p.orders, 1, "recover the original order without repurchase")
			require.Equal(t, 1, p.downloads)
			account := a.accounts[0]
			require.Equal(t, deadline, account.ExpiresAt, "recovery cannot reset a local timer")
			require.Equal(t, 150, account.Concurrency)
			require.Equal(t, "ctx_pool", account.Extra["openai_oauth_responses_websockets_v2_mode"])
			require.NotNil(t, account.ProxyID)
			require.Equal(t, p.lease, account.Extra[AccountSourceExpiryExtraKey])
			require.Equal(t, "supplier_estimate", account.Extra[AccountSourceExpiryOriginExtraKey])
			source, origin := account.SourceExpiresAt()
			require.Equal(t, "supplier_estimate", origin)
			require.Equal(t, p.lease, source.Unix())
			shown, origin := account.supplierReclaimAt()
			require.Equal(t, "supplier_estimate", origin)
			require.Equal(t, source, shown)
			switch mode {
			case "rental":
				require.Equal(t, p.lease+40*60, deadline.Unix(), "use original receipt time plus saved retention")
			case "fixed":
				require.Equal(t, fixed+40*60, deadline.Unix())
			case "health_duration":
				require.InDelta(t, started.Add(75*time.Minute).Unix(), deadline.Unix(), 2)
				require.True(t, account.AutoPauseOnExpired)
			}
			p.order.AccountStatus.Generation = 2
			originalEstimate := *j.LLReceiptExpiresAt
			p.lease += 3600
			refillDue(t, store)
			require.NoError(t, s.run(context.Background(), false))
			require.Equal(t, 1, a.syncs)
			require.Equal(t, deadline, a.accounts[0].ExpiresAt)
			require.Equal(t, "token-2", a.accounts[0].Credentials["access_token"])
			require.Equal(t, originalEstimate, *llState(t, store).Jobs[0].LLReceiptExpiresAt)
			require.False(t, llState(t, store).Jobs[0].needsLLSync(time.Unix(originalEstimate+1, 0)))
		})
	}
}

func TestLLRefillMissingOrInvalidDeadlineStillBlocksImport(t *testing.T) {
	s, _, p, _ := llHarness(t)
	p.order = &llOrder{}
	p.nonLimited = true
	d, err := p.Delivery(context.Background(), "", "")
	require.NoError(t, err)
	for _, provider := range []string{"", refillProvider558669, refillProviderMuze, refillProviderFendudu, refillProviderLL} {
		_, err := s.refillDeliveryInput(context.Background(), &AccountRefillJob{Provider: provider}, d)
		require.ErrorIs(t, err, errRefillMissingLease)
	}
	for _, lease := range []int64{0, -1, time.Now().Add(-time.Minute).Unix(), 253402214400} {
		d.Accounts[0].ExpiresAt = &lease
		_, err := s.refillDeliveryInput(context.Background(), &AccountRefillJob{Provider: refillProviderLL}, d)
		require.ErrorIs(t, err, errRefillMissingLease)
	}
}

func TestLLRefillReceiptMustBeConfirmedAfterDownload(t *testing.T) {
	s, store, p, a := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	require.NoError(t, s.run(context.Background(), false))
	p.order.Status, p.nonLimited = "completed", true
	p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
	p.afterDownload = func() { p.order.Timing = llTiming{} }
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	require.Zero(t, a.creates)
	j := llState(t, store).Jobs[0]
	require.Nil(t, j.LLReceiptExpiresAt)
	require.Contains(t, j.Error, "未提供有效固定租期")
	require.False(t, j.BudgetReleased)
}

func TestLLRefillReceiptEstimateValidation(t *testing.T) {
	const valid = `{"timing":{"limited_account":false,"expires_at":null,"validity_minutes":120,"receipt_source":"download","receipt":{"started_at":1796991115,"estimated_until":1796998315}}}`
	for _, tc := range []struct {
		name   string
		mutate func(*llOrder)
		valid  bool
	}{
		{"download", func(*llOrder) {}, true},
		{"import receipt", func(o *llOrder) { o.Timing.ReceiptSource = "sub2_import" }, true},
		{"waiting", func(o *llOrder) { o.Timing.ReceiptSource = "waiting" }, false},
		{"not started", func(o *llOrder) { o.Timing.Receipt.StartedAt = 0 }, false},
		{"unknown limit", func(o *llOrder) { o.Timing.LimitedAccount = nil }, false},
		{"null deadline", func(o *llOrder) { o.Timing.Receipt.EstimatedUntil = 0 }, false},
		{"different duration", func(o *llOrder) { o.Timing.ValidityMinutes = 100 }, false},
		{"fixed lease", func(o *llOrder) { v := int64(1796998315); o.Timing.ExpiresAt = &v }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var o llOrder
			require.NoError(t, json.Unmarshal([]byte(valid), &o))
			tc.mutate(&o)
			require.Equal(t, tc.valid, o.receiptEstimate() != nil)
		})
	}
}

func TestLLRefillExpiredReceiptNeverRenewsFromImportTime(t *testing.T) {
	s, store, p, a := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	require.NoError(t, s.run(context.Background(), false))
	p.order.Status, p.nonLimited = "completed", true
	p.lease = time.Now().Add(-time.Minute).Unix()
	p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	j := llState(t, store).Jobs[0]
	require.Equal(t, "delivery_expired", j.Status)
	require.Equal(t, p.lease, *j.LLReceiptExpiresAt)
	require.False(t, j.BudgetReleased)
	require.Zero(t, a.creates)
	require.Len(t, p.orders, 1)
}

func TestLLRefillImportErrorsDoNotExposeArbitraryDetails(t *testing.T) {
	require.Contains(t, llImportFailureMessage(errRefillMissingLease), "未提供有效固定租期")
	require.Contains(t, llImportFailureMessage(errors.New("号商交付缺少接入凭据")), "缺少接入凭据")
	require.NotContains(t, llImportFailureMessage(errors.New("failed mk_secret access_token credential")), "mk_secret")
}
