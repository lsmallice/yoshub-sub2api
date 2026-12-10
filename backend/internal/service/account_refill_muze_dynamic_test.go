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

func TestMuzeDynamicCatalogAndOrderProtocol(t *testing.T) {
	for _, tc := range []struct{ sku, tier, mode string }{
		{"pro100xv2", "pro100x", "studio"},
		{"promax", "promax", "standard"},
		{"Night-Max_v3", "Night-Max_v3", "studio"},
	} {
		t.Run(tc.sku, func(t *testing.T) {
			posts := 0
			j := AccountRefillJob{ID: "d8bd88cd-b4a3-5637-92b3-171cf37587c3", MuzeConnectionID: "c1", DeliveryGroupIDs: []int64{2}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/products" {
					_ = json.NewEncoder(w).Encode(map[string]any{"products": []any{map[string]any{"id": tc.sku, "mode": tc.mode, "label": "New product", "remaining": 2, "cardStock": 3}}})
					return
				}
				require.Equal(t, "POST", r.Method)
				require.Equal(t, "/orders", r.URL.Path)
				posts++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				require.Equal(t, tc.sku, body["product"])
				require.Equal(t, float64(1), body["count"])
				order := map[string]any{"id": "new-order", "product": tc.sku}
				if tc.mode == "studio" {
					require.NotContains(t, body, "requestId")
					_ = json.NewEncoder(w).Encode(map[string]any{"order": order, "product": map[string]string{"id": tc.sku}})
				} else {
					require.Equal(t, j.ID, body["requestId"])
					_ = json.NewEncoder(w).Encode(map[string]any{"requestId": j.ID, "orders": []any{order}})
				}
			}))
			defer srv.Close()
			p := newHTTPMuzeProvider()
			p.base = srv.URL
			ctx := context.Background()
			products, err := p.Products(ctx, muzeFixtureToken)
			require.NoError(t, err)
			require.Equal(t, tc.tier, products[0].Plan)
			require.Equal(t, 2, products[0].AvailableNow)
			quotes, ok := allocateMuzeProducts(products, []string{tc.sku}, false, newMuzeHolds())
			require.True(t, ok)
			j.Plan, j.MuzeProductID, j.MuzeStudio = quotes[0].Plan, quotes[0].muzeProductID, quotes[0].muzeStudio
			order, err := p.Order(ctx, muzeFixtureToken, j)
			require.NoError(t, err)
			require.Equal(t, "new-order", order.ID)
			require.Equal(t, 1, posts)
		})
	}
}

func TestMuzeDynamicAutomaticAndDailyRules(t *testing.T) {
	for _, daily := range []bool{false, true} {
		name := "automatic"
		if daily {
			name = "daily-rotation"
		}
		t.Run(name, func(t *testing.T) {
			s, store, p, _, _ := reverseRefillHarness(t)
			p.products = []MuzeProduct{
				{Product: "pro100xv2", Plan: "pro100x", Mode: "studio", Remaining: 2, Stock: 2, AvailableNow: 2},
				{Product: "pro100xv3", Plan: "pro100x", Mode: "studio", Remaining: 2, Stock: 9, AvailableNow: 2},
				{Product: "promax", Plan: "promax", Mode: "standard", Remaining: 5, Stock: 5, AvailableNow: 5},
			}
			if daily {
				seedDailyRefill(t, store, time.Now().Truncate(time.Minute), 3)
			}
			store.mutate(t, func(state *accountRefillState) {
				state.Config.Plan = "pro100xv2"
				state.Config.PlanImportConcurrency = map[string]int{"pro100xv2": 91, "promax": 123}
				if daily {
					state.Config.RotationEnabled = true
					state.Config.Rotation = []AccountRefillRotationStep{{Provider: refillProviderMuze, Plan: "pro100xv2", Count: 2}, {Provider: refillProviderMuze, Plan: "promax", Count: 1}}
				}
				require.NoError(t, state.Config.Validate())
			})
			require.NoError(t, s.run(context.Background(), false))
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.NotEmpty(t, state.Jobs)
			require.Equal(t, "pro100xv2", state.Jobs[0].MuzeProductID)
			require.Equal(t, "pro100x", state.Jobs[0].Plan)
			require.Equal(t, 91, state.Jobs[0].Concurrency)
			if daily {
				require.Len(t, state.Jobs, 3)
				require.Equal(t, "promax", state.Jobs[2].MuzeProductID)
				require.Equal(t, 123, state.Jobs[2].Concurrency)
			}
			p.products[0].Stock, p.products[0].AvailableNow = 0, 0
			_, ok := allocateMuzeProducts(p.products, []string{"pro100xv2"}, false, newMuzeHolds())
			require.False(t, ok, "an exact automatic product cannot silently substitute V3")
		})
	}
}

func TestMuzeDynamicRefreshKeepsSettingsAndQuotaUsesSKU(t *testing.T) {
	s, store, p, _ := muzeHarness(t)
	store.mutate(t, func(state *accountRefillState) {
		state.Config.PlanImportConcurrency = map[string]int{"promax": 91}
		state.Config.PlanQuotaThresholds = map[string]AccountRefillQuotaThreshold{"pro20xv2": {MinRemaining5h: 25}, "pro20x": {MinRemaining5h: 10}}
	})
	p.products = []MuzeProduct{{Product: "promax", Mode: "standard", Plan: "promax", Remaining: 2, Stock: 2, AvailableNow: 2}}
	ctx := context.Background()
	require.NoError(t, s.run(ctx, false))
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Equal(t, "promax", state.Muze.Products[0].Product)
	p.products = []MuzeProduct{}
	store.mutate(t, func(state *accountRefillState) { at := time.Now().Add(-6 * time.Minute); state.Muze.CheckedAt = &at })
	require.NoError(t, s.run(ctx, false))
	state, err = decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Empty(t, state.Muze.Products)
	require.Equal(t, 91, state.Config.PlanImportConcurrency["promax"])
	require.Zero(t, p.orders)
	a := refillTestAccount(time.Now().Add(time.Hour))
	a.Extra = map[string]any{"import_source": "muze_api", "refill_plan": "pro20x", "refill_job_id": "original"}
	jobs := []AccountRefillJob{{ID: "original", AccountID: a.ID, Provider: refillProviderMuze, Plan: "pro20x", MuzeProductID: "pro20xv2"}}
	require.Equal(t, "pro20xv2", refillAccountPlan(&a, jobs))
	require.Equal(t, float64(25), refillQuotaThreshold(state.Config, refillAccountPlan(&a, jobs), refillAccountIsMuze(&a, jobs)).MinRemaining5h)
	delete(state.Config.PlanQuotaThresholds, "pro20xv2")
	require.Equal(t, float64(10), refillQuotaThreshold(state.Config, "pro20xv2", true).MinRemaining5h)
	require.Equal(t, state.Config.MinRemaining5h, refillQuotaThreshold(state.Config, "pro20xv2", false).MinRemaining5h)
	for _, bad := range []string{"bad/id", "__proto__", "constructor", "tk_credential"} {
		require.False(t, validRefillProviderPlan(refillProviderMuze, bad))
	}
}

func TestMuzeDynamicRetryAndCapacityPreserveProduct(t *testing.T) {
	c := refillTestConfig()
	c.Enabled, c.MonitorEnabled, c.PushEnabled = true, true, true
	c.PrimaryProvider, c.Plan = refillProviderMuze, "pro100xv2"
	c.TargetConcurrency, c.ImportConcurrency = 50, 10
	c.PlanImportConcurrency = map[string]int{"pro100x": 80}
	state := accountRefillState{Config: c}
	require.Equal(t, 2, refillCapacityGap(c, 102, 100, refillPlannedPurchasePlans(&state)...))
	c.PlanImportConcurrency["pro100xv2"] = 110
	require.Equal(t, 1, refillCapacityGap(c, 102, 100))
	// The same-looking Fendudu product must not inherit a Muze tier override.
	c.PrimaryProvider = refillProviderFendudu
	delete(c.PlanImportConcurrency, "pro100xv2")
	require.Equal(t, 11, refillCapacityGap(c, 102, 100))
	job := AccountRefillJob{ID: "original", Provider: refillProviderMuze, Plan: "pro100x", MuzeProductID: "pro100xv2", MuzeStudio: true,
		Status: "failed", SupplierStatus: "failed", SupplierID: "order-1", BudgetReleased: true,
		ReplacementPending: true, GroupID: state.Config.GroupID, Mode: state.Config.Mode, CreatedAt: time.Now().Add(-time.Hour)}
	state.Jobs = []AccountRefillJob{job}
	require.Equal(t, refillRoute{refillProviderMuze, "pro100xv2"}, nextRefillPurchaseRoute(&state))
	state.Jobs[0].Status = "processing"
	state.Jobs[0].ReplacementPending = false
	applyRefillTimeoutRetry(&state, state.Jobs, time.Now())
	require.Equal(t, "pro100xv2", state.Evaluation.TimeoutRetryPlan)
	require.Equal(t, refillProviderMuze, state.Evaluation.TimeoutRetryProvider)
	state.Config.RotationEnabled = true
	state.Config.Rotation = []AccountRefillRotationStep{{Provider: refillProviderMuze, Plan: "promax", Count: 1}}
	applyRefillTimeoutRetry(&state, state.Jobs, time.Now())
	require.Equal(t, "promax", state.Evaluation.TimeoutRetryPlan, "rotation intentionally advances to the next selected product")
	state.Config.RotationEnabled, state.Config.Plan = false, "pro20x"
	state.Jobs = nil
	state.Muze.Products = []MuzeProduct{{Product: "pro20xv2", Plan: "pro20x", Mode: "studio", Stock: 10, Remaining: 10, AvailableNow: 10}}
	state.Config.PlanImportConcurrency["pro20xv2"] = 110
	require.Equal(t, 1, refillCapacityGap(state.Config, 102, 100, refillPlannedPurchasePlans(&state)...))
}
