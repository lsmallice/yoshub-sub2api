//go:build unit

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFenduduRequestRecoveryBindsBeforePush(t *testing.T) {
	for _, stateName := range []string{"processing", "completed", "needs_reconciliation"} {
		t.Run(stateName, func(t *testing.T) {
			s, store, _, accounts := fenduduHarness(t)
			ctx := context.Background()
			require.NoError(t, s.Manual(ctx, fenduduRequest()))
			var payload map[string]any
			posts, queries, lists := 0, 0, 0
			created := time.Now().UTC().Add(12 * time.Minute).Format(time.RFC3339Nano)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "rst_fixture", r.Header.Get("X-Api-Key"))
				switch r.URL.Path {
				case "/order":
					posts++
					require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
					persisted, err := decodeAccountRefillState(store.raw)
					require.NoError(t, err)
					require.NotNil(t, persisted.Jobs[0].FenduduOrderPayload)
					require.Equal(t, payload["request_id"], persisted.Jobs[0].FenduduOrderPayload.RequestID)
					_, _ = w.Write([]byte(`{"success":`)) // receipt lost after purchase
				case "/order-request":
					queries++
					require.Equal(t, payload["request_id"], r.URL.Query().Get("request_id"))
					_, _ = fmt.Fprintf(w, `{"success":true,"found":true,"state":%q,"cycle_ids":["rvc_exact"]}`, stateName)
				case "/cycle-detail":
					_, _ = fmt.Fprintf(w, `{"success":true,"cycle":{"id":"rvc_exact","product":"pro20x","status":"paying","created_at":%q}}`, created)
				case "/cycles":
					lists++
				case "/products":
					_, _ = w.Write([]byte(`{"success":true,"products":[{"product":"pro20x","available_now":5}]}`))
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			}))
			defer server.Close()
			p := newHTTPFenduduProvider()
			p.base = server.URL
			s.fendudu = p
			require.NoError(t, s.run(ctx, false))
			restarted := *s
			refillDue(t, store)
			require.NoError(t, restarted.run(ctx, false))
			persisted, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			j := persisted.Jobs[0]
			require.Equal(t, "rvc_exact", j.SupplierID)
			require.True(t, j.FenduduRequestVerified)
			require.Equal(t, "processing", j.Status)
			require.False(t, j.BudgetReleased)
			require.Zero(t, accounts.adopt)
			require.Equal(t, 1, posts)
			require.Equal(t, 1, queries)
			require.Zero(t, lists)
		})
	}
}

func TestFenduduRequestRecoveryUncertainNeverGuessesOrReorders(t *testing.T) {
	for _, body := range []string{
		`{"success":true,"found":false,"state":"not_found"}`,
		`{"success":true,"found":true,"state":"processing","cycle_ids":[]}`,
		`{"success":true,"found":true,"state":"needs_reconciliation","cycle_ids":[]}`,
		`{"success":true,"found":true,"state":"completed","cycle_ids":["rvc_a","rvc_b"]}`,
		`{"success":true,"found":true,"state":"completed","cycle_ids":["rvc_a"],"order_result":{"cycle_ids":["rvc_b"]}}`,
		`{"success":true,"found":true,"state":"completed","request_id":"wrong","cycle_ids":["rvc_a"]}`,
		`{"success":true,"state":"completed","cycle_ids":["rvc_a"]}`,
		`{"success":false,"error":"rvak_fixture 未授权"}`,
	} {
		t.Run(body, func(t *testing.T) {
			s, store, _, _ := fenduduHarness(t)
			require.NoError(t, s.Manual(context.Background(), fenduduRequest()))
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			now := time.Now()
			state.Jobs[0].SubmissionStartedAt = &now
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/order-request", r.URL.Path)
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			p := newHTTPFenduduProvider()
			p.base, s.fendudu = server.URL, p
			_, err = s.recoverFenduduOrder(context.Background(), "rvak_fixture", &state, state.Jobs[0])
			require.Error(t, err)
			require.NotContains(t, err.Error(), "rvak_")
			require.Empty(t, state.Jobs[0].SupplierID)
		})
	}
}

func TestFenduduFrozenPayloadIncludesLocalPushPolicy(t *testing.T) {
	job := AccountRefillJob{ID: "d8bd88cd-b4a3-5637-92b3-171cf37587c3", Plan: "promax", DeliveryGroupIDs: []int64{2},
		DeliveryConfig: AccountRefillDeliveryConfig{Priority: 1, WSMode: "ctx_pool", ProxyMode: "ovh_ipv6"}}
	payload, err := buildFenduduOrderPayload(job)
	require.NoError(t, err)
	job.FenduduOrderPayload = payload
	job.DeliveryConfig.Priority, job.DeliveryConfig.WSMode = 0, "off"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "fixed", body["priority_mode"])
		require.EqualValues(t, 1, body["priority_value"])
		require.Equal(t, "ctx_pool", body["sub2api_ws_mode"])
		require.Equal(t, "", body["push_proxy_mode"])
		require.Equal(t, "push", body["delivery_mode"])
		require.EqualValues(t, 0, body["subscription_schedule"])
		_, _ = w.Write([]byte(`{"success":true,"created":1,"cycle_ids":["rvc_a"]}`))
	}))
	defer server.Close()
	p := newHTTPFenduduProvider()
	p.base = server.URL
	_, err = p.Order(context.Background(), "fixture", job)
	require.NoError(t, err)
}

func TestFenduduRequestConfirmedRejectionReleasesOnlyOriginalReservation(t *testing.T) {
	s, store, _, _ := fenduduHarness(t)
	ctx := context.Background()
	require.NoError(t, s.Manual(ctx, fenduduRequest()))
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/order":
			posts++
			w.WriteHeader(http.StatusBadGateway)
		case "/order-request":
			_, _ = w.Write([]byte(`{"success":true,"found":true,"state":"completed","pending":false,"cycle_ids":[],"order_result":{"success":false,"created":0,"cycle_ids":[],"error":"该产品暂停下单"}}`))
		case "/products":
			_, _ = w.Write([]byte(`{"success":true,"products":[{"product":"pro20x","available_now":5}]}`))
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer server.Close()
	p := newHTTPFenduduProvider()
	p.base, s.fendudu = server.URL, p
	require.NoError(t, s.run(ctx, false))
	refillDue(t, store)
	require.NoError(t, s.run(ctx, false))
	state, err := decodeAccountRefillState(store.raw)
	require.NoError(t, err)
	require.Len(t, state.Jobs, 1)
	require.Equal(t, "failed", state.Jobs[0].Status)
	require.True(t, state.Jobs[0].BudgetReleased)
	require.Equal(t, "该产品暂停下单", state.Jobs[0].SupplierError)
	require.Equal(t, 1, posts)
}
