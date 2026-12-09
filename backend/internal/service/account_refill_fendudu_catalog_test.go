//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFenduduCatalogSupportsNewProductsAndExactOrderIDs(t *testing.T) {
	ctx := context.Background()
	products := []FenduduProduct{
		{Product: "pro50x", Label: "Pro 50X", AvailableNow: 0},
		{Product: "promax", Label: "Pro Max", AvailableNow: 50},
		{Product: "Pro100x-night", Label: "Night 100X rvak_fixture", AvailableNow: 2},
	}
	var submitted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "rvak_fixture", r.Header.Get("X-Api-Key"))
		switch r.URL.Path {
		case "/products":
			require.Equal(t, http.MethodGet, r.Method)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "products": products})
		case "/order":
			require.Equal(t, http.MethodPost, r.Method)
			var body struct {
				Product string `json:"product"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			submitted = append(submitted, body.Product)
			_, _ = w.Write([]byte(`{"success":true,"created":1,"cycle_ids":["fixture"]}`))
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	p := newHTTPFenduduProvider()
	p.base = server.URL
	catalog, err := p.Products(ctx, "rvak_fixture")
	require.NoError(t, err)
	require.Len(t, catalog, 3)
	require.Equal(t, "Night 100X [REDACTED]", catalog[2].Label)
	for _, plan := range []string{"pro50x", "promax", "Pro100x-night"} {
		_, err := p.Order(ctx, "rvak_fixture", AccountRefillJob{ID: "d8bd88cd-b4a3-5637-92b3-171cf37587c3", Plan: plan})
		require.NoError(t, err)
	}
	require.Equal(t, []string{"pro50x", "promax", "Pro100x-night"}, submitted)
	for _, plan := range []string{"", "bad/plan", "__proto__", "rvak_fixture"} {
		_, err := p.Order(ctx, "rvak_fixture", AccountRefillJob{ID: "d8bd88cd-b4a3-5637-92b3-171cf37587c3", Plan: plan})
		require.Error(t, err)
	}
	require.Len(t, submitted, 3)
	products = []FenduduProduct{}
	catalog, err = p.Products(ctx, "rvak_fixture")
	require.NoError(t, err)
	require.Empty(t, catalog, "an empty current catalog replaces stale available products")
}

func TestFenduduCatalogRefreshDoesNotPurchaseAndNeverSubstitutesMax(t *testing.T) {
	s, store, p, _ := fenduduHarness(t)
	ctx := context.Background()
	p.products = []FenduduProduct{{Product: "pro50x"}, {Product: "promax", AvailableNow: 50}}
	r := fenduduRequest()
	r.Plan = "pro50x"
	require.ErrorContains(t, s.Manual(ctx, r), "次数不足")
	p.products[0].AvailableNow = 1
	require.NoError(t, s.Manual(ctx, r))
	p.products = append(p.products, FenduduProduct{Product: "new-catalog-product", AvailableNow: 3})
	catalog, err := s.FenduduCatalog(ctx)
	require.NoError(t, err)
	require.Len(t, catalog.Products, 3)
	p.products = []FenduduProduct{}
	catalog, err = s.FenduduCatalog(ctx)
	require.NoError(t, err)
	require.Empty(t, catalog.Products)
	require.Zero(t, p.orders, "catalog GET must not advance the reserved purchase")
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Len(t, state.Jobs, 1)
	require.Equal(t, "pro50x", state.Jobs[0].Plan)
	require.True(t, state.Jobs[0].activeFendudu())
	require.Nil(t, state.Jobs[0].SubmissionStartedAt)
}

func TestFenduduDynamicProductDeliverySnapshotSurvivesRestart(t *testing.T) {
	for _, plan := range []string{"pro50x", "promax", "Pro100x-night"} {
		for _, enabled := range []bool{true, false} {
			t.Run(plan+"/"+map[bool]string{true: "zstd", false: "uncompressed"}[enabled], func(t *testing.T) {
				ctx := context.Background()
				s, store, p, accounts := fenduduHarness(t)
				p.products = []FenduduProduct{{Product: plan, AvailableNow: 5}}
				store.mutate(t, func(state *accountRefillState) {
					state.Config.PlanImportConcurrency = map[string]int{plan: 83}
					state.Config.Delivery.CodexRequestCompression = &enabled
				})
				r := fenduduRequest()
				r.Plan = plan
				require.NoError(t, s.Manual(ctx, r))
				store.mutate(t, func(state *accountRefillState) {
					changed := !enabled
					state.Config.Delivery.CodexRequestCompression = &changed
					state.Config.PlanImportConcurrency[plan] = 2
				})
				s = &AccountRefillService{store: store, provider: s.provider, fendudu: p, encryptor: s.encryptor, accounts: s.accounts, admin: s.admin, groups: s.groups, loads: s.loads}
				require.NoError(t, s.run(ctx, false))
				pushFenduduFixture(p, accounts)
				accounts.accounts[0].Extra["codex_request_compression"] = !enabled
				refillDue(t, store)
				require.NoError(t, s.run(ctx, false))
				require.Equal(t, 1, p.orders)
				require.Equal(t, 1, accounts.adopt)
				a := accounts.accounts[0]
				require.Equal(t, 83, a.Concurrency)
				require.Equal(t, enabled, a.IsCodexRequestCompressionEnabled())
				require.Equal(t, enabled, a.Extra["codex_request_compression"])
				require.Equal(t, plan, refillAccountPlan(&a, nil), "keep the supplier product ID for its own quota thresholds")
			})
		}
	}
}

func TestFenduduDailyMixedRotationReservesEntireProductBatch(t *testing.T) {
	s, store, p, _ := fenduduHarness(t)
	ctx := context.Background()
	now := time.Now()
	seedDailyRefill(t, store, now.Add(-time.Minute), 4)
	store.mutate(t, func(state *accountRefillState) {
		state.EncryptedToken = "primary-cipher"
		state.Config.PrimaryProvider, state.Config.Plan = refillProviderFendudu, "pro50x"
		state.Config.RotationEnabled = true
		state.Config.Rotation = []AccountRefillRotationStep{
			{Provider: refillProviderFendudu, Plan: "pro50x", Count: 2},
			{Provider: refillProviderFendudu, Plan: "Pro100x-night", Count: 1},
			{Provider: "1208", Plan: "pro5x", Count: 1},
		}
		state.Config.PlanImportConcurrency = map[string]int{"pro50x": 81, "Pro100x-night": 82}
	})
	p.products = []FenduduProduct{{Product: "pro50x", AvailableNow: 1}, {Product: "Pro100x-night", AvailableNow: 1}, {Product: "promax", AvailableNow: 50}}
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.NoError(t, state.Config.Validate())
	persist := func() error { return saveRefillState(&state, func(raw string) error { store.raw = raw; return nil }) }
	reserved, err := s.runRefillDailySchedule(ctx, &state, now, persist)
	require.NoError(t, err)
	require.False(t, reserved)
	require.Empty(t, state.Jobs, "no partial reservation and no Max substitution")
	require.Zero(t, state.RotationCursor)
	p.products[0].AvailableNow = 2
	state.DailyScheduleStatus.RetryAt = time.Time{}
	reserved, err = s.runRefillDailySchedule(ctx, &state, now, persist)
	require.NoError(t, err)
	require.True(t, reserved)
	require.Len(t, state.Jobs, 4)
	require.Equal(t, []string{"pro50x", "pro50x", "Pro100x-night", "pro5x"}, []string{state.Jobs[0].Plan, state.Jobs[1].Plan, state.Jobs[2].Plan, state.Jobs[3].Plan})
	for _, job := range state.Jobs[:3] {
		require.True(t, job.activeFendudu())
		require.Equal(t, "s2e_fixture", job.FenduduConnectionID)
	}
	require.Equal(t, 81, state.Jobs[0].Concurrency)
	require.Equal(t, 82, state.Jobs[2].Concurrency)
	reserved, err = s.runRefillDailySchedule(ctx, &state, now, persist)
	require.NoError(t, err)
	require.False(t, reserved)
	require.Len(t, state.Jobs, 4, "a successful daily receipt cannot reserve twice")
	require.Zero(t, p.orders)
}
