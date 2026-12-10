//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMuzePro50Catalog(t *testing.T) {
	for _, tc := range []struct {
		name, sku, mode, blocked string
		remaining, stock         int
		expired, closed          bool
		available                int
	}{
		{name: "live-studio", sku: "pro50xv2", mode: "studio", remaining: 2, stock: 3, available: 2},
		{name: "implicit-studio", sku: "pro50xv2", remaining: 2, stock: 1, available: 1},
		{name: "standard", sku: "pro50x", remaining: 2, stock: 3, available: 2},
		{name: "out-of-stock", sku: "pro50xv2", mode: "studio", remaining: 2, blocked: "该套餐当前无库存"},
		{name: "out-of-quota", sku: "pro50xv2", mode: "studio", stock: 3, blocked: "该套餐次数已用完"},
		{name: "expired", sku: "pro50xv2", mode: "studio", remaining: 2, stock: 3, expired: true, blocked: "该套餐已到期"},
		{name: "closed", sku: "pro50xv2", mode: "studio", remaining: 2, stock: 3, closed: true, blocked: "号商已暂停该商品接单"},
		{name: "unknown-mode", sku: "pro50xv2", mode: "other", remaining: 2, stock: 3, blocked: "号商未提供可识别的购买模式，请联系号商确认"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "GET", r.Method)
				require.Equal(t, "/products", r.URL.Path)
				_ = json.NewEncoder(w).Encode(map[string]any{"products": []any{map[string]any{"id": tc.sku, "label": "ChatGPT Pro 50x V2", "mode": tc.mode, "remaining": tc.remaining, "cardStock": tc.stock, "expired": tc.expired, "closed": tc.closed}}})
			}))
			defer srv.Close()
			p := newHTTPMuzeProvider()
			p.base = srv.URL
			products, err := p.Products(context.Background(), muzeFixtureToken)
			require.NoError(t, err)
			require.Len(t, products, 1)
			require.Equal(t, "pro50x", products[0].Plan)
			require.Equal(t, tc.available, products[0].AvailableNow)
			require.Equal(t, tc.blocked, products[0].BlockedReason)
		})
	}
}

func TestMuzePro50QuotaIsIndependentAndSharedAcrossVersions(t *testing.T) {
	products := []MuzeProduct{
		{Product: "pro20xv2", Plan: "pro20x", Mode: "studio", Remaining: 20, Stock: 20, AvailableNow: 20},
		{Product: "pro50x", Plan: "pro50x", Mode: "standard", Remaining: 2, Stock: 1, AvailableNow: 1},
		{Product: "pro50xv2", Plan: "pro50x", Mode: "studio", Remaining: 2, Stock: 3, AvailableNow: 2},
	}
	held := newMuzeHolds()
	held.add("pro20x", "pro20xv2")
	quotes, ok := allocateMuzeProducts(products, []string{"pro50x", "pro50xv2"}, true, held)
	require.True(t, ok)
	require.Len(t, quotes, 2)
	require.Equal(t, "pro50xv2", quotes[1].muzeProductID)
	require.True(t, quotes[1].muzeStudio)
	_, ok = allocateMuzeProducts(products, []string{"pro50xv2"}, true, held)
	require.False(t, ok, "standard and V2 share the two prepaid 50x orders")
	_, ok = allocateMuzeProducts(products, []string{"pro20xv2"}, true, held)
	require.True(t, ok, "50x reservations must not consume the 20x quota")
}

func TestMuzePro50ManualHTTPDelivery(t *testing.T) {
	for _, override := range []bool{false, true} {
		t.Run(fmt.Sprintf("plan-concurrency-%t", override), func(t *testing.T) {
			s, store, _, accounts := muzeHarness(t)
			store.mutate(t, func(state *accountRefillState) {
				state.Config.ImportConcurrency = 70
				state.Config.DeliveryGroupIDs = []int64{2, 3}
				state.Config.Delivery.Priority = 8
				if override {
					state.Config.PlanImportConcurrency = map[string]int{"pro50x": 83, "pro20x": 99}
				}
			})
			var posts atomic.Int32
			var pushed atomic.Bool
			lease := time.Now().Add(time.Hour).Truncate(time.Second)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /products":
					fmt.Fprint(w, `{"products":[{"id":"pro50xv2","label":"ChatGPT Pro 50x V2","mode":"studio","remaining":2,"cardStock":3}]}`)
				case "GET /connections":
					fmt.Fprint(w, `{"connections":[{"id":"s2e_fixture","isDefault":true,"enabled":true,"provider":"sub2api"}]}`)
				case "POST /orders":
					posts.Add(1)
					state, err := decodeAccountRefillState(store.raw)
					require.NoError(t, err)
					require.NotNil(t, state.Jobs[0].SubmissionStartedAt)
					var body map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					require.Equal(t, map[string]any{"product": "pro50xv2", "connectionId": "s2e_fixture", "count": float64(1), "groups": []any{float64(2), float64(3)}}, body)
					fmt.Fprint(w, `{"order":{"id":"order50","product":"pro50xv2"},"product":{"id":"pro50xv2"}}`)
				case "GET /orders/order50":
					order := map[string]any{"id": "order50", "product": "pro50xv2", "connectionId": "s2e_fixture", "pushProvider": "sub2api", "createdAt": time.Now().Format(time.RFC3339Nano), "displayStage": "loggingIn"}
					if pushed.Load() {
						order["pushStatus"], order["displayStage"] = "pushed", "using"
						order["sub2apiAccountId"], order["accountEmail"] = 344, "fixture@example.test"
						order["refundDueAt"] = lease.Format(time.RFC3339)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"order": order})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			p := newHTTPMuzeProvider()
			p.base, s.muze = srv.URL, p
			ctx := context.Background()
			r := muzeRequest()
			r.Plan = "pro50xv2"
			require.NoError(t, s.Manual(ctx, r))
			require.NoError(t, s.Manual(ctx, r))
			require.Zero(t, posts.Load())
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Len(t, state.Jobs, 1)
			require.Equal(t, "pro50x", state.Jobs[0].Plan)
			require.Equal(t, "pro50xv2", state.Jobs[0].MuzeProductID)
			require.True(t, state.Jobs[0].MuzeStudio)
			store.mutate(t, func(state *accountRefillState) {
				state.Config.ImportConcurrency = 2
				state.Config.PlanImportConcurrency = map[string]int{"pro50x": 3}
			})
			require.NoError(t, s.run(ctx, false))
			accounts.accounts = []Account{{ID: 344, Name: "supplier name", CreatedAt: time.Now(), Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Credentials: map[string]any{"email": "fixture@example.test", "access_token": "fixture", "refresh_token": "refresh"}, Extra: map[string]any{}}}
			pushed.Store(true)
			refillDue(t, store)
			require.NoError(t, s.run(ctx, false))
			require.Equal(t, int32(1), posts.Load())
			require.Equal(t, 1, accounts.adopt)
			wantConcurrency := 70
			if override {
				wantConcurrency = 83
			}
			require.Equal(t, wantConcurrency, accounts.accounts[0].Concurrency)
			require.Equal(t, []int64{2, 3}, accounts.accounts[0].GroupIDs)
			require.Equal(t, 8, accounts.accounts[0].Priority)
			require.Equal(t, "pro50xv2", accounts.accounts[0].Extra["refill_plan"])
			state, err = decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Equal(t, "imported", state.Jobs[0].Status)
		})
	}
}
