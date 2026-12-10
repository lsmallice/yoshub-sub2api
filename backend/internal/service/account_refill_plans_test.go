//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type dynamicRefillProvider struct {
	*refillTestProvider
	items []RefillQuote
}

func (p *dynamicRefillProvider) Catalog(context.Context, string) (*RefillCatalog, error) {
	return &RefillCatalog{Available: 500, Items: p.items}, nil
}

func (p *dynamicRefillProvider) Submit(_ context.Context, _ string, job AccountRefillJob) (*RefillProviderJob, error) {
	state, err := decodeAccountRefillState(p.store.raw)
	require.NoError(p.t, err)
	require.NotEmpty(p.t, state.Jobs, "the order must be durable before submitting")
	require.GreaterOrEqual(p.t, state.Usage[job.CreatedAt.In(refillTimezone).Format("2006-01-02")].Points, job.Price)
	p.submitted = append(p.submitted, job)
	quantity := 1
	return &RefillProviderJob{ID: "supplier-" + job.ID, Status: "queued", Service: "refill", Plan: job.Plan, Price: job.Price, PriceVersion: job.PriceVersion, Format: "sub2api", Quantity: &quantity}, nil
}

func dynamicRefillHarness(t *testing.T, plan string) (*AccountRefillService, *refillTestStore, *dynamicRefillProvider) {
	t.Helper()
	s, store, original, _ := refillHarness(t)
	p := &dynamicRefillProvider{original, []RefillQuote{{Service: "refill", Plan: plan, Label: "Supplier plan", Price: 150, PriceVersion: 42, Enabled: true}}}
	s.provider = p
	store.mutate(t, func(state *accountRefillState) {
		state.Config.Plan = plan
		state.Config.MaxUnitPrice = 200
		state.Config.PlanImportConcurrency = map[string]int{plan: 85}
	})
	return s, store, p
}

func TestRefillDynamicPlanConfigurationAndProviderBoundaries(t *testing.T) {
	for _, plan := range []string{"pro50x", "business-v3.2027", "future_tier_200"} {
		c := refillTestConfig()
		c.Plan = plan
		c.RotationEnabled = true
		c.Rotation = []AccountRefillRotationStep{{Provider: "1208", Plan: plan, Count: 1}}
		c.DailySchedule = &AccountRefillDailySchedule{Time: "12:00", Quantity: 1, Plan: plan}
		c.PlanImportConcurrency = map[string]int{plan: 85}
		c.PlanQuotaThresholds = map[string]AccountRefillQuotaThreshold{plan: {MinRemaining5h: 10}}
		require.NoError(t, c.Validate())
		for _, provider := range []string{refillProvider558669} {
			c.PrimaryProvider = provider
			require.Error(t, c.Validate(), "do not broaden other supplier protocols")
			c.PrimaryProvider = "1208"
			c.Rotation[0].Provider = provider
			require.Error(t, c.Validate())
			c.Rotation[0].Provider = "1208"
		}
	}
	for _, plan := range []string{"", "../pro50x", "pro50x/other", "pro50x\n", "pro 50x", "__proto__", "constructor", "prototype", strings.Repeat("a", 129)} {
		c := refillTestConfig()
		c.Plan = plan
		require.Error(t, c.Validate())
	}
}

func TestRefillDynamicManualUsesCurrentQuoteAndRetainsReceipt(t *testing.T) {
	for _, plan := range []string{"pro50x", "business-v3.2027"} {
		t.Run(plan, func(t *testing.T) {
			s, store, p := dynamicRefillHarness(t, plan)
			store.mutate(t, func(state *accountRefillState) { state.Config.Enabled, state.Config.MonitorEnabled = false, false })
			r := manualRequest()
			r.Plan = plan
			require.NoError(t, s.Manual(context.Background(), r))
			require.Empty(t, p.submitted)
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Len(t, state.Jobs, 1)
			require.Equal(t, plan, state.Jobs[0].Plan)
			require.Equal(t, int64(42), state.Jobs[0].PriceVersion)
			require.Equal(t, 150.0, state.Jobs[0].Price)
			require.Equal(t, 85, state.Jobs[0].Concurrency)
			require.NoError(t, s.run(context.Background(), false))
			require.Len(t, p.submitted, 1)
			p.items = nil
			store.mutate(t, func(state *accountRefillState) { state.Revision++ })
			require.NoError(t, s.Manual(context.Background(), r), "an accepted receipt remains valid after catalog/config changes")
			state, err = decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Len(t, state.Jobs, 1)
			r.Plan = "other-plan"
			require.Error(t, s.Manual(context.Background(), r))
		})
	}
}

func TestRefillDynamicPlanRejectsUnavailableOrOverBudgetWithoutReservation(t *testing.T) {
	for _, scenario := range []string{"disabled", "missing", "recharge", "price", "budget"} {
		t.Run(scenario, func(t *testing.T) {
			s, store, p := dynamicRefillHarness(t, "pro50x")
			switch scenario {
			case "disabled":
				p.items[0].Enabled = false
			case "missing":
				p.items = nil
			case "recharge":
				p.items[0].Service = "recharge"
			case "price":
				store.mutate(t, func(state *accountRefillState) { state.Config.MaxUnitPrice = 100 })
			case "budget":
				store.mutate(t, func(state *accountRefillState) { state.Config.DailyMaxPoints = 100 })
			}
			r := manualRequest()
			r.Plan = "pro50x"
			require.Error(t, s.Manual(context.Background(), r))
			state, err := decodeAccountRefillState(store.raw)
			require.NoError(t, err)
			require.Empty(t, state.Jobs)
			require.Empty(t, p.submitted)
		})
	}
}

func TestRefillDynamicPlanAutomaticAndDailyRoutes(t *testing.T) {
	for _, daily := range []bool{false, true} {
		s, store, p := dynamicRefillHarness(t, "pro50x")
		if daily {
			seedDailyRefill(t, store, time.Now().Add(-time.Minute).Truncate(time.Minute), 1)
			store.mutate(t, func(state *accountRefillState) { state.Config.DailySchedule.Plan = "pro50x" })
		}
		require.NoError(t, s.run(context.Background(), false))
		state, err := decodeAccountRefillState(store.raw)
		require.NoError(t, err)
		require.Len(t, state.Jobs, 1)
		require.Equal(t, "pro50x", state.Jobs[0].Plan)
		require.Equal(t, 85, state.Jobs[0].Concurrency)
		require.Equal(t, 150.0, state.Jobs[0].Price)
		if daily {
			require.Equal(t, 1, state.DailyScheduleStatus.LastQuantity)
		} else {
			require.Len(t, p.submitted, 1)
		}
	}
}

func TestRefillDynamicPlanQuotaAndTimeoutRetainIdentity(t *testing.T) {
	now := time.Now()
	plan := "business-v3.2027"
	c := refillTestConfig()
	c.PlanQuotaThresholds = map[string]AccountRefillQuotaThreshold{plan: {MinRemaining5h: 25}}
	a := refillTestAccount(now.Add(time.Hour))
	a.Extra = map[string]any{"refill_plan": plan}
	require.Equal(t, plan, refillAccountPlan(&a, nil))
	require.Equal(t, 25.0, refillQuotaThreshold(c, refillAccountPlan(&a, nil), false).MinRemaining5h)
	a.Extra["refill_plan"] = "pro_20x"
	require.Equal(t, "pro_20x", refillAccountPlan(&a, nil), "supplier IDs must not be rewritten as credential aliases")
	a.Extra = map[string]any{"refill_job_id": "delivered"}
	require.Equal(t, "pro_20x", refillAccountPlan(&a, []AccountRefillJob{{ID: "delivered", AccountID: a.ID, Plan: "pro_20x"}}))
	state := &accountRefillState{Config: c}
	jobs := []AccountRefillJob{{ID: "original", Plan: plan, Status: "processing", CreatedAt: now.Add(-time.Hour)}}
	require.NotNil(t, refillTimeoutCandidate(state, jobs, now))
	require.Equal(t, plan, refillTimeoutCandidate(state, jobs, now).Plan)
}

func TestRefillDynamicCatalogValidatesIdentifiersAndDuplicates(t *testing.T) {
	for _, scenario := range []string{"enabled", "disabled", "invalid", "duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			items := []RefillQuote{{Service: "refill", Plan: "pro50x", Label: "Pro 50x", Price: 150, PriceVersion: 2, Enabled: scenario != "disabled"}}
			if scenario == "invalid" {
				items[0].Plan = "../bad"
			}
			if scenario == "duplicate" {
				items = append(items, items[0])
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/catalog", r.URL.Path)
				require.NoError(t, json.NewEncoder(w).Encode(RefillCatalog{Available: 500, Items: items}))
			}))
			defer server.Close()
			p := &httpRefillProvider{base: server.URL, client: server.Client()}
			catalog, err := p.Catalog(context.Background(), "fixture")
			if scenario == "invalid" || scenario == "duplicate" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, items, catalog.Items)
		})
	}
}
