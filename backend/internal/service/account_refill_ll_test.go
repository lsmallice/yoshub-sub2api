//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type llFixture struct {
	t             *testing.T
	store         *refillTestStore
	products      []LLProduct
	wallet        LLWallet
	orders        []AccountRefillJob
	order         *llOrder
	submitErr     error
	deliveryErr   error
	downloads     int
	lease         int64
	missingLease  bool
	nonLimited    bool
	afterDownload func()
	catalogErr    error
}

func (p *llFixture) Catalog(context.Context, string) ([]LLProduct, *LLWallet, error) {
	return p.products, &p.wallet, p.catalogErr
}
func (p *llFixture) Submit(_ context.Context, _ string, j AccountRefillJob) (*llOrder, error) {
	state, err := decodeAccountRefillState(p.store.raw)
	require.NoError(p.t, err)
	var stored *AccountRefillJob
	for i := range state.Jobs {
		if state.Jobs[i].ID == j.ID {
			stored = &state.Jobs[i]
		}
	}
	require.NotNil(p.t, stored)
	require.NotNil(p.t, stored.SubmissionStartedAt)
	require.Equal(p.t, j.LLOrder, stored.LLOrder)
	p.orders = append(p.orders, j)
	if p.order == nil {
		p.order = &llOrder{ID: "order-1", ProductID: j.Plan, Quantity: 1, AmountCents: j.LLOrder.ExpectedPriceCents, Status: "awaiting_seller", DeliveryChoice: "download"}
	}
	copy := *p.order
	return &copy, p.submitErr
}
func (p *llFixture) Status(_ context.Context, _ string, id string) (*llOrder, error) {
	require.Equal(p.t, p.order.ID, id)
	copy := *p.order
	return &copy, nil
}
func (p *llFixture) Delivery(context.Context, string, string) (*RefillDelivery, error) {
	p.downloads++
	if p.deliveryErr != nil {
		return nil, p.deliveryErr
	}
	var d RefillDelivery
	require.NoError(p.t, json.Unmarshal([]byte(fmt.Sprintf(`{"type":"sub2api-data","version":1,"proxies":[],"accounts":[{"name":"fixture","platform":"openai","type":"oauth","credentials":{"access_token":"token-%d","refresh_token":"refresh","email":"fixture@example.test","chatgpt_account_id":"acct-1"}}]}`, p.order.AccountStatus.Generation)), &d))
	if p.nonLimited {
		limited := false
		p.order.Timing = llTiming{LimitedAccount: &limited, EstimatedUntil: &p.lease}
		p.order.Timing.ValidityMinutes = 120
		p.order.Timing.ReceiptSource = "download"
		p.order.Timing.Receipt.StartedAt = p.lease - 120*60
		p.order.Timing.Receipt.EstimatedUntil = p.lease
	} else if !p.missingLease {
		limited := true
		p.order.Timing = llTiming{LimitedAccount: &limited, ExpiresAt: &p.lease}
	}
	if p.afterDownload != nil {
		p.afterDownload()
	}
	return &d, nil
}

type llAccounts struct {
	*refillTestAccounts
	syncs int
}

func (a *llAccounts) SyncLLDelivery(_ context.Context, j AccountRefillJob, d *RefillDelivery) error {
	for i := range a.accounts {
		account := &a.accounts[i]
		if account.ID != j.AccountID {
			continue
		}
		credentials, err := refreshedRefillCredentials(account, j, d, "ll_api")
		if err != nil {
			return err
		}
		if credentials != nil {
			account.Credentials = credentials
			account.Extra["refill_delivery_version"] = j.DeliveryVersion
			a.syncs++
		}
		return nil
	}
	return ErrAccountNotFound
}
func llHarness(t *testing.T) (*AccountRefillService, *refillTestStore, *llFixture, *llAccounts) {
	s, store, legacy, accounts := refillHarness(t)
	p := &llFixture{t: t, store: store, products: []LLProduct{{ID: "product-50x", Title: "Pro 50x", PriceCents: 6500}}, wallet: LLWallet{AvailableCents: 100000, PurchasingPowerCents: 100000}, lease: time.Now().Add(time.Hour).Unix()}
	a := &llAccounts{refillTestAccounts: accounts}
	s.ll, s.admin = p, a
	store.mutate(t, func(v *accountRefillState) {
		v.Config.Enabled, v.Config.MonitorEnabled = false, false
		v.Config.LL = &LLRefillLimits{MaxUnitPriceCents: 10000, DailyMaxCents: 100000}
		v.Config.PrimaryProvider = refillProviderLL
		v.Config.Plan = "product-50x"
		v.EncryptedToken = ""
		v.LL = llRefillState{BaseURL: "https://market.example.test/api/customer/v1", EncryptedToken: "ciphertext", FundingMode: "auto", TokenHash: "ll-fixture"}
	})
	t.Cleanup(func() { require.Empty(t, legacy.submitted) })
	return s, store, p, a
}
func llRequest() ManualAccountRefillRequest {
	r := manualRequest()
	r.Provider, r.Plan = refillProviderLL, "product-50x"
	return r
}
func llState(t *testing.T, store *refillTestStore) accountRefillState {
	v, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	return v
}

func TestLLRefillImmutablePurchaseAndCrashRecovery(t *testing.T) {
	s, store, p, a := llHarness(t)
	ctx := context.Background()
	r := llRequest()
	store.mutate(t, func(v *accountRefillState) {
		v.Config.ImportConcurrency = 87
		v.Config.Delivery.Priority = 8
		v.Config.Delivery.WSMode = "off"
		v.Config.Delivery.ModelMapping = map[string]string{"keep": "mapping"}
		v.Config.DeliveryGroupIDs = []int64{2, 3}
	})
	require.NoError(t, s.Manual(ctx, r))
	require.NoError(t, s.Manual(ctx, r))
	require.Empty(t, p.orders)
	p.submitErr = &refillProviderTemporaryError{"lost response"}
	require.NoError(t, s.run(ctx, false))
	first := p.orders[0]
	require.NotNil(t, first.LLOrder)
	p.products[0].PriceCents = 9000
	store.mutate(t, func(v *accountRefillState) {
		v.LL.FundingMode = "self"
		v.Config.ImportConcurrency = 2
		v.Config.Delivery.Priority = 99
	})
	refillDue(t, store)
	p.submitErr = nil
	require.NoError(t, s.run(ctx, false))
	require.Len(t, p.orders, 2)
	require.Equal(t, first.LLOrder, p.orders[1].LLOrder)
	require.Equal(t, first.ID, p.orders[1].ID)
	p.order.Status = "completed"
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.Zero(t, p.downloads, "completed alone is not JSON readiness")
	p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
	a.failAfterCreate = true
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.Equal(t, 1, a.creates)
	a.failAfterCreate = false
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.Equal(t, 1, a.creates)
	j := llState(t, store).Jobs[0]
	require.Equal(t, "imported", j.Status)
	require.Equal(t, p.lease, *j.SupplierExpiresAt)
	account := a.accounts[0]
	require.Equal(t, 87, account.Concurrency)
	require.Equal(t, 8, account.Priority)
	require.Equal(t, []int64{2, 3}, account.GroupIDs)
	require.Equal(t, "off", account.Extra["openai_oauth_responses_websockets_v2_mode"])
	require.Equal(t, "ll_api", account.Extra["import_source"])
	require.Equal(t, 1, p.downloads)
	v := llState(t, store)
	day := time.Now().In(refillTimezone).Format("2006-01-02")
	require.Equal(t, int64(6500), v.LL.Usage[day])
	require.Zero(t, v.Usage[day].Points)
	require.Equal(t, 1, v.Usage[day].Count)
	p.order.AccountStatus.Generation = 2
	a.accounts[0].Concurrency = 99
	a.accounts[0].Status = "inactive"
	expiry := a.accounts[0].ExpiresAt
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	require.Equal(t, 1, a.syncs)
	require.Equal(t, 99, a.accounts[0].Concurrency)
	require.Equal(t, "inactive", a.accounts[0].Status)
	require.Equal(t, expiry, a.accounts[0].ExpiresAt)
	require.Equal(t, "token-2", a.accounts[0].Credentials["access_token"])
	require.Equal(t, first.LLOrder.ExpectedPriceCents, int64(6500))
}

func TestLLRefillFailureClassificationAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		failed bool
	}{{"price", 409, "PRICE_CHANGED_CONFIRM", true}, {"stock", 409, "OUT_OF_STOCK", true}, {"balance", 402, "INSUFFICIENT_BALANCE", true}, {"conflict", 409, "IDEMPOTENCY_KEY_REUSED", false}, {"removed", 410, "CUSTOMER_ORDER_REMOVED", false}, {"server", 503, "PRICE_CHANGED_CONFIRM", false}, {"auth", 401, "CUSTOMER_API_AUTH_REQUIRED", false}, {"rate", 429, "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, p, _ := llHarness(t)
			require.NoError(t, s.Manual(context.Background(), llRequest()))
			p.submitErr = &llAPIError{remote: &refillProviderError{code: tc.status}, code: tc.code}
			require.NoError(t, s.run(context.Background(), false))
			v := llState(t, store)
			j := v.Jobs[0]
			require.Equal(t, tc.failed, j.Status == "failed")
			require.Equal(t, tc.failed, j.BudgetReleased)
			require.Equal(t, tc.failed, confirmedRefillFailure(j))
			require.False(t, j.ReplacementPending, "manual rejection never purchases a replacement")
			require.Len(t, v.Jobs, 1)
			if tc.failed {
				require.Zero(t, v.LL.Usage[j.CreatedAt.In(refillTimezone).Format("2006-01-02")])
			}
		})
	}
}

func TestLLRefillUnknownLeaseAndDeliveryWait(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			s, store, p, a := llHarness(t)
			require.NoError(t, s.Manual(context.Background(), llRequest()))
			require.NoError(t, s.run(context.Background(), false))
			p.order.Status = "completed"
			p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
			p.missingLease = missing
			p.order.Timing.EstimatedUntil = &p.lease
			if !missing {
				p.deliveryErr = &llAPIError{remote: &refillProviderError{code: 409}, code: "SUB2_JSON_NOT_READY"}
			}
			refillDue(t, store)
			require.NoError(t, s.run(context.Background(), false))
			require.Zero(t, a.creates)
			j := llState(t, store).Jobs[0]
			require.True(t, j.pending())
			require.False(t, j.BudgetReleased)
			require.Nil(t, j.SupplierExpiresAt)
		})
	}
}

func TestLLRefillGuardsAndReadOnlyPreview(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*accountRefillState, *llFixture)
	}{
		{"budget", func(v *accountRefillState, p *llFixture) { v.Config.LL.DailyMaxCents = 6499 }},
		{"price", func(v *accountRefillState, p *llFixture) { v.Config.LL.MaxUnitPriceCents = 6499 }},
		{"funds cannot mix", func(v *accountRefillState, p *llFixture) { p.wallet = LLWallet{4000, 4000, 8000} }},
		{"missing", func(v *accountRefillState, p *llFixture) { p.products = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, p, _ := llHarness(t)
			store.mutate(t, func(v *accountRefillState) { tc.mutate(v, p) })
			require.Error(t, s.Manual(context.Background(), llRequest()))
			require.Empty(t, p.orders)
			require.NoError(t, s.Check(context.Background()))
			require.Empty(t, p.orders)
		})
	}
}

func TestLLRefillNoPurchaseBeforeDurableSave(t *testing.T) {
	s, store, p, _ := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	v := llState(t, store)
	require.Error(t, s.advanceLL(context.Background(), &v, &v.Jobs[0], func() error { return errors.New("disk failure") }))
	require.Empty(t, p.orders)
}

func TestLLRefillAutomaticRotationAndDailyBatch(t *testing.T) {
	s, store, p, _ := llHarness(t)
	ctx := context.Background()
	store.mutate(t, func(v *accountRefillState) {
		v.Config.Enabled, v.Config.MonitorEnabled = true, true
		v.Config.RotationEnabled = true
		v.Config.Rotation = []AccountRefillRotationStep{{Provider: "ll", Plan: "product-50x", Count: 2}, {Provider: "1208", Plan: "pro5x", Count: 1}}
	})
	require.NoError(t, s.run(ctx, false))
	v := llState(t, store)
	require.Len(t, p.orders, 1)
	require.Equal(t, 1, v.RotationCursor)
	require.NotNil(t, v.Jobs[0].LLOrder)
	s2, store2, p2, _ := llHarness(t)
	store2.mutate(t, func(v *accountRefillState) {
		v.Config.DailySchedule = &AccountRefillDailySchedule{Enabled: true, Time: time.Now().In(refillTimezone).Format("15:04"), Quantity: 2, Plan: "product-50x"}
		v.DailyScheduleStatus.NextAt = time.Now().Add(-time.Second)
		v.Config.LL.DailyMaxCents = 12999
	})
	require.NoError(t, s2.run(ctx, false))
	require.Empty(t, llState(t, store2).Jobs)
	require.Empty(t, p2.orders)
	store2.mutate(t, func(v *accountRefillState) {
		v.Config.LL.DailyMaxCents = 13000
		v.DailyScheduleStatus.RetryAt = time.Time{}
	})
	require.NoError(t, s2.run(ctx, false))
	v = llState(t, store2)
	require.Len(t, v.Jobs, 2)
	require.NotNil(t, v.Jobs[0].LLOrder)
	require.Empty(t, p2.orders)
	require.Equal(t, int64(13000), v.LL.Usage[time.Now().In(refillTimezone).Format("2006-01-02")])
}

func TestLLRefillHTTPContractAndReplayedBody(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer mk_fixture", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/wallet":
			fmt.Fprint(w, `{"available_cents":6500,"shared_credit_available_cents":5000,"purchasing_power_cents":11500}`)
		case "/products":
			require.Equal(t, "100", r.URL.Query().Get("page_size"))
			fmt.Fprint(w, `{"items":[{"id":"product-50x","title":"Pro50X","price_cents":6500,"stock":2}],"total":1}`)
		case "/orders":
			require.Equal(t, "POST", r.Method)
			require.Equal(t, "king-refill-test-job-123456", r.Header.Get("Idempotency-Key"))
			body, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(body))
			var payload map[string]any
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, map[string]any{"product_id": "product-50x", "expected_price_cents": float64(6500), "quantity": float64(1), "delivery_choice": "download", "allow_reservation": false, "funding_mode": "auto", "buyer_note": "king-refill-test-job-123456"}, payload)
			fmt.Fprint(w, `{"request_id":"request-1","quantity":1,"total_cents":6500,"replayed":true,"orders":[{"id":"order-1","product_id":"product-50x","quantity":1,"amount_cents":6500,"delivery_choice":"download","status":"awaiting_seller"}]}`)
		case "/orders/order-1":
			fmt.Fprint(w, `{"id":"order-1","product_id":"product-50x","quantity":1,"amount_cents":6500,"delivery_choice":"download","status":"completed","account_status":{"can_download_json":true,"generation":1}}`)
		case "/orders/order-1/json":
			require.Equal(t, "sub2", r.URL.Query().Get("kind"))
			fmt.Fprint(w, `{"proxies":[],"accounts":[{"platform":"openai","type":"oauth","credentials":{"access_token":"fixture"}}]}`)
		default:
			t.Errorf("unexpected paid or push endpoint %s", r.URL.Path)
		}
	}))
	defer server.Close()
	p := &httpLLProvider{base: server.URL, client: server.Client()}
	ctx := context.Background()
	products, wallet, err := p.Catalog(ctx, "mk_fixture")
	require.NoError(t, err)
	require.Equal(t, int64(6500), products[0].PriceCents)
	require.Equal(t, int64(6500), wallet.available("auto"))
	j := AccountRefillJob{ID: "test-job-123456", Provider: "ll", Plan: "product-50x", PriceVersion: 6500}
	stampLLJob(&j, &accountRefillState{})
	for range 2 {
		o, err := p.Submit(ctx, "mk_fixture", j)
		require.NoError(t, err)
		require.NoError(t, validateLLOrder(o, j))
	}
	require.Equal(t, bodies[0], bodies[1])
	o, err := p.Status(ctx, "mk_fixture", "order-1")
	require.NoError(t, err)
	require.True(t, o.AccountStatus.CanDownloadJSON)
	d, err := p.Delivery(ctx, "mk_fixture", "order-1")
	require.NoError(t, err)
	require.NoError(t, validateRefillDelivery(d))
}

func TestLLRefillHTTPFailuresAreRedactedAndNotReinterpreted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":{"code":"mk_fixture secret"}}`)
	}))
	defer server.Close()
	p := &httpLLProvider{base: server.URL, client: server.Client()}
	_, err := p.Status(context.Background(), "mk_fixture", "order-1")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "mk_fixture")
	var api *llAPIError
	require.ErrorAs(t, err, &api)
	require.False(t, api.rejectedPurchase())
	require.Equal(t, 90*time.Second, api.remote.retryAfter)
	for _, url := range []string{"http://example.com", "https://user:secret@example.com", "https://example.com?token=secret", "https://example.com/other"} {
		_, err := normalizeLLBaseURL(url)
		require.Error(t, err)
	}
	base, err := normalizeLLBaseURL("https://market.example.com/")
	require.NoError(t, err)
	require.Equal(t, "https://market.example.com/api/customer/v1", base)
	blocked := newHTTPLLProvider(server.URL)
	_, err = blocked.Status(context.Background(), "mk_fixture", "order-1")
	require.Error(t, err)
	require.False(t, validLLID("mk_credential"))
	require.False(t, validLLID("../order"))
	require.False(t, validLLToken("mk_token\nvalue"))
	require.True(t, validLLToken("mk_fixture_key"))
}

func TestLLRefillRateLimitAndCrossGroupReservations(t *testing.T) {
	s, base, p, _ := llHarness(t)
	ctx := context.Background()
	root := &refillGroupedTestStore{refillTestStore: base, children: map[int64]*refillTestStore{}}
	s.store = root
	p.wallet.AvailableCents, p.wallet.PurchasingPowerCents = 10000, 10000
	require.NoError(t, s.Manual(ctx, llRequest()))
	child, err := s.ForGroup(ctx, 3)
	require.NoError(t, err)
	view, err := child.View(ctx)
	require.NoError(t, err)
	require.True(t, view.LL.TokenConfigured)
	require.Zero(t, view.LL.DailyCents)
	require.False(t, view.Config.Enabled)
	c := view.Config
	c.LL = &LLRefillLimits{10000, 100000}
	require.NoError(t, child.Configure(ctx, c, "", view.Revision))
	r := llRequest()
	r.GroupID = 3
	require.ErrorContains(t, child.Manual(ctx, r), "预占")
	v := llState(t, base)
	for range 50 {
		require.NoError(t, s.reserveLLRequest(ctx, &v, func() error { return saveRefillState(&v, func(raw string) error { base.raw = raw; return nil }) }))
	}
	otherRaw, err := child.store.Read(ctx)
	require.NoError(t, err)
	other, err := decodeAccountRefillState(otherRaw)
	require.NoError(t, err)
	require.Error(t, child.reserveLLRequest(ctx, &other, func() error { return nil }), "same key shares its minute limit")
	require.NotContains(t, fmt.Sprintf("%+v", view.LL), "ciphertext")
}

func TestLLRefillRejectsMismatchedOrderWithoutImport(t *testing.T) {
	s, store, p, a := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	require.NoError(t, s.run(context.Background(), false))
	p.order.ProductID = "other-product"
	p.order.Status = "completed"
	p.order.AccountStatus.CanDownloadJSON = true
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	j := llState(t, store).Jobs[0]
	require.Equal(t, "supplier_unknown", j.Status)
	require.False(t, j.BudgetReleased)
	require.Zero(t, a.creates)
	require.Zero(t, p.downloads)
}

func TestLLRefillCatalogRejectsMissingWalletAndOversizedBody(t *testing.T) {
	for _, body := range []string{`{}`, `{"available_cents":-1,"shared_credit_available_cents":0,"purchasing_power_cents":0}`, strings.Repeat(" ", 2*1024*1024+1)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		p := &httpLLProvider{base: server.URL, client: server.Client()}
		_, _, err := p.Catalog(context.Background(), "mk_fixture")
		require.Error(t, err)
		server.Close()
	}
}

func TestLLRefillCatalogFailureDoesNotBlockOriginalDelivery(t *testing.T) {
	s, store, p, a := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	require.NoError(t, s.run(context.Background(), false))
	p.order.Status = "completed"
	p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
	p.catalogErr = &refillProviderTemporaryError{"catalog unavailable"}
	store.mutate(t, func(v *accountRefillState) { v.LL.CheckedAt = nil })
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	require.Equal(t, 1, a.creates)
	require.Equal(t, "imported", llState(t, store).Jobs[0].Status)
}

func TestLLRefillChangedGenerationDoesNotInstallUnverifiedCredentials(t *testing.T) {
	s, store, p, a := llHarness(t)
	require.NoError(t, s.Manual(context.Background(), llRequest()))
	require.NoError(t, s.run(context.Background(), false))
	p.order.Status = "completed"
	p.order.AccountStatus = llAccountStatus{CanDownloadJSON: true, Generation: 1}
	p.afterDownload = func() { p.order.AccountStatus.Generation++ }
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	require.Zero(t, a.creates)
	p.afterDownload = nil
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	require.Equal(t, 1, a.creates)
	p.order.AccountStatus.Generation++
	p.afterDownload = func() { p.order.AccountStatus.Generation++ }
	before := a.accounts[0].Credentials["access_token"]
	refillDue(t, store)
	require.NoError(t, s.run(context.Background(), false))
	require.Zero(t, a.syncs)
	require.Equal(t, before, a.accounts[0].Credentials["access_token"])
}

func TestLLRefillRequestReservationFailureStopsHTTPAndStateWrites(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; fmt.Fprint(w, `{}`) }))
	defer server.Close()
	errExpected := &llRequestReservationError{cause: errors.New("save unavailable")}
	p := &httpLLProvider{base: server.URL, client: server.Client(), beforeRequest: func(context.Context) error { return errExpected }}
	j := AccountRefillJob{ID: "test-job-123456", Provider: "ll", Plan: "product-50x", PriceVersion: 6500}
	stampLLJob(&j, &accountRefillState{})
	_, err := p.Submit(context.Background(), "mk_fixture", j)
	require.ErrorIs(t, err, errExpected)
	require.Zero(t, calls)
	s, _, _, _ := llHarness(t)
	saves := 0
	err = s.failLL(&accountRefillState{}, &j, errExpected, func() error { saves++; return nil })
	require.ErrorIs(t, err, errExpected)
	require.Zero(t, saves)
}

func TestLLRefillRejectsOrderAlreadyClaimedByAnotherTask(t *testing.T) {
	s, store, p, a := llHarness(t)
	first := llRequest()
	require.NoError(t, s.Manual(context.Background(), first))
	require.NoError(t, s.run(context.Background(), false))
	second := llRequest()
	second.Force = true
	require.NoError(t, s.Manual(context.Background(), second))
	require.NoError(t, s.run(context.Background(), false))
	v := llState(t, store)
	require.Len(t, v.Jobs, 2)
	require.Equal(t, "supplier_unknown", v.Jobs[0].Status)
	require.Empty(t, v.Jobs[0].SupplierID)
	require.Equal(t, "order-1", v.Jobs[1].SupplierID)
	require.Zero(t, a.creates)
	require.Len(t, p.orders, 2)
}

func TestLLRefillDefaultAddressDoesNotConfigureOrRetargetConnection(t *testing.T) {
	state, err := decodeAccountRefillState("")
	require.NoError(t, err)
	view := state.viewLL()
	require.Equal(t, defaultLLBaseURL, view.BaseURL)
	require.False(t, view.TokenConfigured)
	require.Empty(t, state.LL.BaseURL)

	state.LL.EncryptedToken = "existing-ciphertext"
	require.Empty(t, state.viewLL().BaseURL)
	state.LL.BaseURL = "https://custom.example.test/api/customer/v1"
	require.Equal(t, state.LL.BaseURL, state.viewLL().BaseURL)
}

func TestLLRefillConfigurationPreservesPendingIdentityAndSecrets(t *testing.T) {
	s, store, p, _ := llHarness(t)
	ctx := context.Background()
	require.NoError(t, s.ConfigureLL(ctx, "https://MARKET.example.test:443", "mk_fixture_key", "auto", 1))
	v := llState(t, store)
	require.Equal(t, "https://market.example.test/api/customer/v1", v.LL.BaseURL)
	view, err := s.View(ctx)
	require.NoError(t, err)
	raw, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "mk_fixture_key")
	require.NotContains(t, string(raw), "encrypted_token")
	r := llRequest()
	r.Revision = v.Revision
	require.NoError(t, s.Manual(ctx, r))
	require.ErrorContains(t, s.ConfigureLL(ctx, v.LL.BaseURL, "mk_other_key", "auto", v.Revision), "原单")
	require.ErrorContains(t, s.ConfigureLL(ctx, "https://other.example.test", "", "auto", v.Revision), "重新填写")
	require.Empty(t, p.orders)
}

func TestLLRefillOriginalReceiptSurvivesConcurrentManualCalls(t *testing.T) {
	s, store, p, _ := llHarness(t)
	s.store = &llLockedTestStore{refillTestStore: store}
	r := llRequest()
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for range 20 {
		wg.Add(1)
		go func() { defer wg.Done(); results <- s.Manual(context.Background(), r) }()
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	require.Len(t, llState(t, store).Jobs, 1)
	require.Empty(t, p.orders)
}

type llLockedTestStore struct {
	*refillTestStore
	mu sync.Mutex
}

func (s *llLockedTestStore) WithLock(ctx context.Context, fn func(string, func(string) error) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refillTestStore.WithLock(ctx, fn)
}
func (s *llLockedTestStore) Read(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refillTestStore.Read(ctx)
}
