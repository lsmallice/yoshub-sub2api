//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAccountRiskCapacitySwitchLegacyAndExplicitOff(t *testing.T) {
	var c AccountRiskConfig
	require.NoError(t, json.Unmarshal([]byte(`{"enabled":true}`), &c))
	require.True(t, c.CapacityEnabled)
	require.True(t, DefaultAccountRiskConfig().CapacityEnabled)
	require.NoError(t, json.Unmarshal([]byte(`{"enabled":true,"capacity_enabled":false}`), &c))
	b, err := json.Marshal(c)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &c))
	require.False(t, c.CapacityEnabled)
}

func TestAccountRiskCapacitySwitchKeepsScheduledProbes(t *testing.T) {
	s, store, _, loads, now := riskHarness()
	c := &store.state.Rules[7].Config
	c.CapacityEnabled, c.ProbeScope, c.ProbeIntervalSeconds = false, "all", 10
	loads.err = errors.New("disabled capacity sampling must not read loads")
	jobs, err := s.tick(context.Background(), now)
	require.NoError(t, err)
	require.Empty(t, jobs)
	jobs, err = s.tick(context.Background(), now.Add(10*time.Second))
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	for _, job := range jobs {
		require.Equal(t, accountRiskProbeAll, job.pending.Kind)
	}
	require.Empty(t, store.stopped)
	require.Empty(t, store.state.Rules[7].Observation.CapacityChecks)
}

func TestAccountRiskCapacitySwitchInvalidatesRunningProbe(t *testing.T) {
	s, store, accounts, _, now := riskHarness()
	job := riskCapacityDueJob(t, s, now)
	c := store.state.Rules[7].Config
	c.CapacityEnabled = false
	require.NoError(t, s.Configure(context.Background(), 7, 1, c))
	require.Error(t, s.validateProbeReservation(context.Background(), job))
	require.NoError(t, s.finishProbe(context.Background(), job, AccountRiskProbeResult{Completed: true, Text: "21"}, nil, now.Add(12*time.Second)))
	_, err := s.tick(context.Background(), now.Add(13*time.Second))
	require.NoError(t, err)
	require.Empty(t, store.state.CapacityPauses)
	require.Empty(t, store.resumed, "disabling cannot override an existing pause")
	require.False(t, accounts.pool[0].Schedulable)
}

func TestAccountRiskGroupsKeepIndependentSwitchesAndRunTogether(t *testing.T) {
	s, store, accounts, _, now := riskHarness()
	pool := &autoFastTestAccounts{pool: map[int64]*Account{}}
	for i := range accounts.pool {
		a := accounts.pool[i]
		pool.pool[a.ID] = &a
		b := a
		b.ID += 10
		b.GroupIDs = []int64{8}
		pool.pool[b.ID] = &b
	}
	s.accounts = &riskGroupAccounts{autoFastTestAccounts: pool}
	c := store.state.Rules[7].Config
	c.ProbeScope, c.ProbeIntervalSeconds, c.CapacityEnabled = "all", 10, false
	require.NoError(t, s.Configure(context.Background(), 7, 1, c))
	c.CapacityEnabled, c.FirstBelowPercent = true, 20
	require.NoError(t, s.Configure(context.Background(), 8, 0, c))
	require.False(t, store.state.Rules[7].Config.CapacityEnabled)
	require.Equal(t, 60, store.state.Rules[7].Config.FirstBelowPercent)
	_, err := s.tick(context.Background(), now)
	require.NoError(t, err)
	jobs, err := s.tick(context.Background(), now.Add(10*time.Second))
	require.NoError(t, err)
	require.Len(t, jobs, 4)
	counts := map[int64]int{}
	for _, job := range jobs {
		counts[job.pending.GroupID]++
	}
	require.Equal(t, map[int64]int{7: 2, 8: 2}, counts)
}

type riskGroupAccounts struct{ *autoFastTestAccounts }

func (a *riskGroupAccounts) GetByIDs(ctx context.Context, ids []int64) ([]*Account, error) {
	var out []*Account
	for _, id := range ids {
		v, err := a.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func TestRiskAPIFallbackExcludedFromSamplingAndCrossGroupActions(t *testing.T) {
	for _, active := range []bool{false, true} {
		s, store, accounts, now := riskFallbackHarness()
		a := &accounts.pool[0]
		a.Schedulable, a.GroupIDs = active, []int64{7, 8}
		c := DefaultAccountRiskConfig()
		c.Enabled, c.CapacityEnabled, c.ProbeScope = true, false, "all"
		c.ProbeIntervalSeconds, c.RateLimit429Threshold = 10, 1
		c.ModelMismatchAction, c.Notify401Enabled = "stop", true
		c.CustomErrorEnabled, c.CustomErrorThreshold = true, 1
		c.CustomErrorRules = []AccountRiskErrorMatch{{Status: 401}}
		store.state.Rules[8] = &AccountRiskRule{GroupID: 8, Config: c}
		s.counter429 = &risk429TestCounter{}
		_, err := s.tick(context.Background(), now)
		require.NoError(t, err)
		jobs, err := s.tick(context.Background(), now.Add(time.Minute))
		require.NoError(t, err)
		require.Empty(t, jobs)
		require.Zero(t, store.state.Rules[8].Observation.EligibleAccounts)
		for _, custom := range []bool{false, true} {
			for _, token := range []string{"first", "second"} {
				stopped, err := s.handleRiskBurst(context.Background(), a, token, now, 401, nil, custom)
				require.NoError(t, err)
				require.False(t, stopped)
			}
		}
		require.NoError(t, s.HandleModelMismatch(context.Background(), 8, a, "gpt-6.1-sol", "wrong-model", now))
		s.reporter401().record(context.Background(), 8, a, accountRiskBusiness401, "gateway", "401")
		require.Empty(t, store.state.Rules[8].Events)
		require.Empty(t, s.counter429.(*risk429TestCounter).counts)
		require.Empty(t, store.stopped)
		require.Equal(t, active, a.Schedulable)
		// Disabling the fallback role restores ordinary rules immediately.
		store.state.Rules[7].Config.APIFallback.Enabled = false
		a.Schedulable = true
		require.NoError(t, s.HandleModelMismatch(context.Background(), 8, a, "gpt-6.1-sol", "wrong-model", now))
		require.Equal(t, []int64{99}, store.stopped)
	}
}

func TestRiskAPIFallbackDesignationDiscardsRunning401Probe(t *testing.T) {
	s, store, accounts, _, now := riskHarness()
	accounts.pool = accounts.pool[:1]
	accounts.pool[0].Type = AccountTypeAPIKey
	r := store.state.Rules[7]
	r.Config.Probe401Enabled, r.Config.Notify401Enabled = true, true
	job := reserveAccountRiskProbe(store.state, r, accounts.pool[0], riskAccountSignature(&accounts.pool[0]), accountRiskProbeSingle, "", now)
	c := DefaultAccountRiskConfig()
	c.Enabled, c.APIFallback = true, &AccountRiskAPIFallbackConfig{Enabled: true, AccountID: 1}
	accounts.pool[0].GroupIDs = []int64{7, 8}
	require.NoError(t, s.Configure(context.Background(), 8, 0, c))
	require.Error(t, s.validateProbeReservation(context.Background(), job))
	result := AccountRiskProbeResult{UpstreamStatus: 401, auth401: &riskProbe401Evidence{ownerID: 1, identity: riskModelAccountIdentity(&accounts.pool[0]), failure: credential401Unauthorized}}
	require.NoError(t, s.finishProbe(context.Background(), job, result, errors.New("401"), now))
	require.True(t, accounts.pool[0].Schedulable)
	require.Equal(t, StatusActive, accounts.pool[0].Status)
	require.Empty(t, r.Events)
	require.Empty(t, store.state.ActiveProbes)
}

func TestAPIFallbackErrorHandlersPreserveScheduling(t *testing.T) {
	s, store, accounts, _ := riskFallbackHarness()
	a := &accounts.pool[0]
	a.Schedulable = true
	limiter := &RateLimitService{accountRiskStore: store}
	gateway := &OpenAIGatewayService{accountRisk: s, rateLimitService: limiter}
	for _, status := range []int{400, 401, 402, 403, 429, 500, 503, 529} {
		require.False(t, limiter.HandleUpstreamError(context.Background(), a, status, nil, []byte(`{"error":{"message":"Unauthorized"}}`)))
		require.Equal(t, ErrorPolicySkipped, limiter.CheckErrorPolicy(context.Background(), a, status, nil))
		require.False(t, gateway.handleOpenAIAccountUpstreamError(context.Background(), a, status, nil, nil))
	}
	require.False(t, limiter.HandleTempUnschedulable(context.Background(), a, 503, []byte("overloaded")))
	require.False(t, limiter.HandleStreamTimeout(context.Background(), a, "model"))
	require.False(t, limiter.HandleUpstreamModelNotFound(context.Background(), a, "model", 404, nil))
	require.False(t, limiter.HandleOpenAIImageRateLimit(context.Background(), a, 429, http.Header{}, nil))
	require.False(t, limiter.ObserveOpenAIAPIKeyHealthFailure(context.Background(), a, errors.New("EOF")))
	gateway.tempUnscheduleOpenAITransportError(context.Background(), a, "dial failed", time.Minute)
	require.False(t, gateway.isOpenAIAccountRuntimeBlocked(a))
	require.True(t, a.Schedulable)
}

func TestAPIFallbackIgnoresAutomaticQuotaAndImageCooldown(t *testing.T) {
	s, store, accounts, now := riskFallbackHarness()
	a := &accounts.pool[0]
	a.Credentials = map[string]any{accountSchedulingThresholdCredentialKey: 80}
	a.Extra = map[string]any{"codex_7d_used_percent": 95.0, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339)}
	require.True(t, EvaluateAccountSchedulingThreshold(a, nil, now).ShouldPause)
	require.NoError(t, s.reconcileAPIFallbacks(context.Background(), now))
	require.True(t, a.Schedulable, "a quota rule must not block backup activation")
	require.Equal(t, "active", store.state.Rules[7].APIFallback.State)
	repo := &fallbackPolicyAccountRepo{account: a}
	limiter := &RateLimitService{accountRepo: repo, accountRiskStore: store}
	require.False(t, limiter.ApplyAccountSchedulingThreshold(context.Background(), a))
	gateway := &OpenAIGatewayService{accountRepo: repo, accountRisk: s, rateLimitService: limiter}
	gateway.coolOpenAIImagesInsufficientBalance(context.Background(), a)
	gateway.coolOpenAIImagesOAuthTool(context.Background(), a)
	require.NotContains(t, a.Extra, "model_rate_limits")
	require.True(t, a.Schedulable)
}

func TestAutoFastAPIFallbackExemptionRestoresOwnedFlagAndExcludesCount(t *testing.T) {
	s, store, a, now := autoFastHarness()
	a.Type = AccountTypeAPIKey
	require.NoError(t, s.tick(context.Background(), now))
	require.True(t, a.IsOpenAIForceFastEnabled())
	_, riskStore, _, _ := riskFallbackHarness()
	riskStore.state.Rules[7].Config.APIFallback.AccountID = a.ID
	s.riskStore = riskStore
	require.NoError(t, s.tick(context.Background(), now.Add(time.Minute)))
	require.False(t, a.IsOpenAIForceFastEnabled())
	require.Empty(t, store.state.Managed)
	require.Zero(t, store.state.Rules[7].EligibleAccounts)
	// A manual FAST setting remains authoritative while fallback is configured.
	a.Extra[OpenAIForceFastExtraKey] = true
	require.NoError(t, s.tick(context.Background(), now.Add(2*time.Minute)))
	require.True(t, a.IsOpenAIForceFastEnabled())
	require.Empty(t, store.state.Managed)
}

type fallbackPolicyAccountRepo struct {
	AccountRepository
	account *Account
	errors  int
}

func (r *fallbackPolicyAccountRepo) GetByID(context.Context, int64) (*Account, error) {
	return r.account, nil
}

func (r *fallbackPolicyAccountRepo) SetError(context.Context, int64, string) error {
	r.errors++
	return nil
}

type fallbackPolicyPlanRepo struct {
	ScheduledTestPlanRepository
	advanced int
}

func (r *fallbackPolicyPlanRepo) UpdateAfterRun(context.Context, int64, time.Time, time.Time) error {
	r.advanced++
	return nil
}

func TestAPIFallbackSkipsStandaloneScheduledPlan(t *testing.T) {
	_, store, accounts, _ := riskFallbackHarness()
	repo := &fallbackPolicyAccountRepo{account: &accounts.pool[0]}
	plans := &fallbackPolicyPlanRepo{}
	runner := &ScheduledTestRunnerService{
		planRepo: plans, accountTestSvc: &AccountTestService{accountRepo: repo},
		rateLimitSvc: &RateLimitService{accountRiskStore: store},
	}
	runner.runOnePlan(context.Background(), &ScheduledTestPlan{ID: 1, AccountID: 99, CronExpression: "*/5 * * * *", AutoRecover: true})
	require.Equal(t, 1, plans.advanced)
	require.Zero(t, repo.errors)
}

func TestAPIFallbackNormalAPIAccountStillHandles401(t *testing.T) {
	_, store, accounts, _ := riskFallbackHarness()
	a := accounts.pool[0]
	a.ID = 100
	repo := &fallbackPolicyAccountRepo{account: &a}
	limiter := &RateLimitService{accountRepo: repo, accountRiskStore: store}
	require.True(t, limiter.HandleUpstreamError(context.Background(), &a, 401, nil, []byte(`{"error":{"message":"invalid API key"}}`)))
	require.Equal(t, 1, repo.errors)
	// Changing the configured role releases the old fallback immediately.
	store.state.Rules[7].Config.APIFallback.AccountID = 100
	require.False(t, limiter.HandleUpstreamError(context.Background(), &a, 401, nil, nil))
	require.Equal(t, 1, repo.errors)
	a.ID = 99
	require.True(t, limiter.HandleUpstreamError(context.Background(), &a, 401, nil, nil))
	require.Equal(t, 2, repo.errors)
}

func TestAPIFallbackManualChatTestStillReturns401WithoutStoppingAccount(t *testing.T) {
	risk, _, accounts, _ := riskFallbackHarness()
	a := &accounts.pool[0]
	a.Schedulable = true
	upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(401, `{"error":{"message":"invalid API key"}}`)}}
	repo := &openAIAccountTestRepo{}
	s := &AccountTestService{httpUpstream: upstream, accountRepo: repo, openaiGatewayService: &OpenAIGatewayService{accountRisk: risk}}
	c, recorder := newTestContext()
	err := s.testOpenAIChatCompletionsConnection(c, a, "gpt-6.1-sol", "hi", "https://api.openai.com", "test-api-key")
	require.Error(t, err)
	require.Contains(t, recorder.Body.String(), "401")
	require.Len(t, upstream.requests, 1)
	require.Zero(t, repo.setErrorID)
	require.True(t, a.Schedulable)
}

func TestRiskAPIFallbackLeavesOrdinarySingleProbeWorking(t *testing.T) {
	s, store, accounts, _, now := riskHarness()
	accounts.pool[1].Type = AccountTypeAPIKey
	c := &store.state.Rules[7].Config
	c.APIFallback = &AccountRiskAPIFallbackConfig{Enabled: true, AccountID: 2}
	c.ProbeIntervalSeconds = 10
	_, err := s.tick(context.Background(), now)
	require.NoError(t, err)
	jobs, err := s.tick(context.Background(), now.Add(10*time.Second))
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, int64(1), jobs[0].account.ID)
	s.runProbe(context.Background(), jobs[0])
	require.Equal(t, 1, s.probe.(*riskTestProbe).calls)
	require.Empty(t, store.state.ActiveProbes)
}

func TestRiskAPIFallbackCancelsQueuedRiskNotification(t *testing.T) {
	s, store, _, now := riskFallbackHarness()
	r := store.state.Rules[7]
	r.Config.NotifyEnabled = true
	r.Events = []AccountRiskEvent{{ID: "old-event", AccountID: 99, At: now, Kind: "custom_error", Action: "stop", Notification: "pending"}}
	notifier := &riskNoticeStub{}
	s.notifier = notifier
	require.NoError(t, s.deliverNotification(context.Background(), now))
	require.Empty(t, notifier.messages)
	require.Equal(t, "cancelled", r.Events[0].Notification)
}
