package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"
)

type RefillEmergencyConfig struct {
	Enabled bool `json:"enabled"`
	Limit   int  `json:"limit"`
}

type refillEmergencyState struct {
	Since             time.Time     `json:"since"`
	Members           []int64       `json:"members"`
	BoostedMembers    []int64       `json:"boosted_members"`
	NormalConcurrency map[int64]int `json:"normal_concurrency,omitempty"`
}

// Snapshot every existing OAuth member, including disabled ones. Reactivating
// an ordinary old account or editing its group bindings is not a new delivery.
func (s *AccountRefillService) enterRefillEmergency(ctx context.Context, state *accountRefillState) error {
	c := state.Config
	if c.EmergencyConcurrency == nil || !c.EmergencyConcurrency.Enabled || state.Emergency != nil || c.GroupID <= 0 {
		return nil
	}
	accounts, err := s.accounts.ListAllWithFilters(ctx, PlatformOpenAI, AccountTypeOAuth, "", "", c.GroupID, "")
	if err != nil {
		return errors.New("无法读取应急并发的现有账号，下次核对原任务")
	}
	jobs, err := s.evaluationJobs(ctx, state)
	if err != nil {
		return err
	}
	members := make([]int64, 0, len(accounts))
	for i := range accounts {
		a := &accounts[i]
		if a.IsOpenAIOAuth() && !a.IsShadow() && slices.Contains(a.GroupIDs, c.GroupID) {
			members = append(members, a.ID)
		}
	}
	slices.Sort(members)
	now := time.Now()
	state.Emergency = &refillEmergencyState{Since: now, Members: members, NormalConcurrency: refillEmergencyNormalConcurrency(accounts)}
	state.Emergency.BoostedMembers = refillEmergencyHealthyMembers(state, accounts, jobs, now)
	state.EmergencyGeneration++
	return nil
}

// Reevaluate every pre-refill member on each tick. A recovered old account can
// regain its override without counting as a new delivery or ending the emergency.
// Accounts that are still unavailable, depleted or expiring remain excluded.
func refillEmergencyHealthyMembers(state *accountRefillState, accounts []Account, jobs []AccountRefillJob, now time.Time) []int64 {
	e := state.Emergency
	candidates := e.Members
	eligible := make([]int64, 0, len(candidates))
	protected := make(map[int64]bool)
	for i := range accounts {
		a := &accounts[i]
		base, known := e.NormalConcurrency[a.ID]
		protected[a.ID] = accountRiskConcurrencyProtected(a) || known && concurrencyWasReduced(base, a.Concurrency)
	}
	evaluation := evaluateAccountRefill(state.Config, accounts, nil, jobs, now)
	for _, row := range evaluation.Accounts {
		if row.State != "ready" || protected[row.ID] ||
			row.MinRemaining5h > 0 && row.Remaining5h != nil && *row.Remaining5h <= row.MinRemaining5h ||
			row.MinRemaining7d > 0 && row.Remaining7d != nil && *row.Remaining7d <= row.MinRemaining7d {
			continue
		}
		if _, existed := slices.BinarySearch(candidates, row.ID); existed {
			eligible = append(eligible, row.ID)
		}
	}
	slices.Sort(eligible)
	return eligible
}

func (s *AccountRefillService) checkRefillStock(ctx context.Context, state *accountRefillState, err error) error {
	var shortage *refillSupplyUnavailable
	if errors.As(err, &shortage) && shortage.stock {
		return s.enterRefillEmergency(ctx, state)
	}
	return nil
}

func (s *AccountRefillService) confirmRefillFailure(ctx context.Context, state *accountRefillState, job *AccountRefillJob) error {
	if job.ManualRequestID == "" && job.Reason != "手动补号" && job.AccountID == 0 && job.GroupID == state.Config.GroupID {
		if err := s.enterRefillEmergency(ctx, state); err != nil {
			return err
		}
	}
	markRefillFailureReplacement(state, job)
	return nil
}

// On import the account has been bound and its configured status applied.
// A transient lookup failure keeps the order successful. The next tick retries recovery.
func (s *AccountRefillService) finishEmergencyDelivery(ctx context.Context, state *accountRefillState, j *AccountRefillJob) {
	if state.Emergency == nil || j.AccountID == 0 || !slices.Contains(j.DeliveryGroupIDs, state.Config.GroupID) {
		return
	}
	rows, err := s.accounts.GetByIDs(ctx, []int64{j.AccountID})
	if err != nil {
		return
	}
	for _, a := range rows {
		if a != nil && a.ID == j.AccountID && usableRefillEmergencyMember(a, state.Config.GroupID) {
			state.Emergency = nil
			state.EmergencyGeneration++
			return
		}
	}
}

func usableRefillEmergencyMember(a *Account, groupID int64) bool {
	return a.IsOpenAIOAuth() && !a.IsShadow() && a.IsSchedulable() && slices.Contains(a.GroupIDs, groupID)
}

// Called under the refill writer lock. This also observes accounts imported or
// assigned by an administrator or delivered by another group's order.
func (s *AccountRefillService) recoverRefillEmergency(ctx context.Context, state *accountRefillState, persist func() error) error {
	e := state.Emergency
	if e == nil {
		return nil
	}
	accounts, err := s.accounts.ListByGroup(ctx, state.Config.GroupID)
	if err != nil {
		return nil // Keep the override and continue processing in-flight deliveries.
	}
	delivered := make(map[int64]bool)
	for _, job := range state.Jobs {
		if job.Status == "imported" && job.FinishedAt != nil && !job.FinishedAt.Before(e.Since) {
			delivered[job.AccountID] = true
		}
	}
	for i := range accounts {
		a := &accounts[i]
		if !usableRefillEmergencyMember(a, state.Config.GroupID) {
			continue
		}
		// A supplier can stage its new account before activation and only
		// finish applying the delivery settings during this emergency.
		if _, existed := slices.BinarySearch(e.Members, a.ID); existed && !delivered[a.ID] {
			continue
		}
		state.Emergency = nil
		state.EmergencyGeneration++
		return persist()
	}
	jobs, err := s.evaluationJobs(ctx, state)
	if err != nil {
		return nil // Retry eligibility without blocking an in-flight delivery.
	}
	upgraded := e.NormalConcurrency == nil
	if upgraded {
		e.NormalConcurrency = refillEmergencyNormalConcurrency(accounts)
	}
	eligible := refillEmergencyHealthyMembers(state, accounts, jobs, time.Now())
	if upgraded || e.BoostedMembers == nil || !slices.Equal(e.BoostedMembers, eligible) {
		e.BoostedMembers = eligible
		state.EmergencyGeneration++
		return persist()
	}
	return nil
}

// Persist before publishing. An older cross-instance sample must never undo
// a locally observed recovery. The gateway only reads immutable snapshots.
func (s *AccountRefillService) saveRefillRuntime(state *accountRefillState, save func(string) error) error {
	if err := saveRefillState(state, save); err != nil {
		return err
	}
	s.publishRefillEmergency(state)
	return nil
}

type refillEmergencyLimits struct {
	generation int64
	limit      int
	members    []int64
	normal     map[int64]int
}

func (s *AccountRefillService) restoreRefillEmergencies(ctx context.Context) {
	stores, ok := s.store.(AccountRefillGroupStore)
	if !ok {
		return
	}
	rows, err := stores.ListRules(ctx)
	if err != nil {
		return // The regular sampler will retry.
	}
	for _, raw := range rows {
		if state, err := decodeAccountRefillState(raw); err == nil {
			s.publishRefillEmergency(&state)
		}
	}
}

func (s *AccountRefillService) publishRefillEmergency(state *accountRefillState) {
	loads, ok := s.loads.(*ConcurrencyService)
	if !ok || loads == nil || state.EmergencyGeneration == 0 {
		return
	}
	group := state.Config.GroupID
	var next *refillEmergencyLimits
	for {
		prev, loaded := loads.refillEmergency.Load(group)
		if loaded && prev.(*refillEmergencyLimits).generation >= state.EmergencyGeneration {
			return
		}
		if next == nil {
			next = &refillEmergencyLimits{generation: state.EmergencyGeneration}
			if c := state.Config.EmergencyConcurrency; c != nil && c.Enabled && state.Emergency != nil {
				next.limit, next.members = c.Limit, slices.Clone(state.Emergency.BoostedMembers)
				next.normal = maps.Clone(state.Emergency.NormalConcurrency)
			}
		}
		if !loaded {
			if _, raced := loads.refillEmergency.LoadOrStore(group, next); !raced {
				return
			}
		} else if loads.refillEmergency.CompareAndSwap(group, prev, next) {
			return
		}
	}
}

func (s *ConcurrencyService) refillLimit(group, account int64, normal int) int {
	if limit, active := s.refillEmergencyLimit(group, account); active {
		if v, ok := s.refillEmergency.Load(group); ok {
			if base, known := v.(*refillEmergencyLimits).normal[account]; known && concurrencyWasReduced(base, normal) {
				return normal
			}
		}
		return limit
	}
	return normal
}

func (s *ConcurrencyService) refillEmergencyLimit(group, account int64) (int, bool) {
	if s != nil && group > 0 {
		if v, ok := s.refillEmergency.Load(group); ok {
			e := v.(*refillEmergencyLimits)
			if e.limit > 0 {
				if _, found := slices.BinarySearch(e.members, account); found {
					return e.limit, true
				}
			}
		}
	}
	return 0, false
}

func (s *ConcurrencyService) refillTransportAccount(group int64, a *Account) *Account {
	if a == nil {
		return nil
	}
	limit := s.refillAccountLimit(group, a)
	if limit == a.Concurrency {
		return a
	}
	copy := *a
	copy.Concurrency = limit
	return &copy
}

func refillEmergencyNormalConcurrency(accounts []Account) map[int64]int {
	normal := make(map[int64]int, len(accounts))
	for _, a := range accounts {
		normal[a.ID] = a.Concurrency
	}
	return normal
}

func concurrencyWasReduced(previous, current int) bool {
	return current > 0 && (previous <= 0 || current < previous)
}

// A persisted risk reduction remains authoritative even in a later emergency.
// Raising the saved limit explicitly releases this protection.
const AccountRiskConcurrencyLimitExtraKey = "yoshub_risk_concurrency_limit"

func accountRiskConcurrencyProtected(a *Account) bool {
	if a == nil || a.Concurrency <= 0 {
		return false
	}
	limit, ok := schedulingQuotaNumber(a.Extra[AccountRiskConcurrencyLimitExtraKey])
	return ok && limit > 0 && float64(a.Concurrency) <= limit
}

func (s *ConcurrencyService) refillAccountLimit(group int64, a *Account) int {
	if accountRiskConcurrencyProtected(a) {
		return a.Concurrency
	}
	return s.refillLimit(group, a.ID, a.Concurrency)
}

type refillGroupKey struct{}

func WithRefillSchedulingGroup(ctx context.Context, groupID *int64) context.Context {
	id := derefGroupID(groupID)
	if refillSchedulingGroup(ctx) == id {
		return ctx
	}
	return context.WithValue(ctx, refillGroupKey{}, id)
}

func refillSchedulingGroup(ctx context.Context) int64 {
	id, _ := ctx.Value(refillGroupKey{}).(int64)
	return id
}

func (s *OpenAIGatewayService) refillLoadFactor(ctx context.Context, groupID *int64, a *Account) int {
	return s.concurrencyService.AccountSchedulingLoadFactor(ctx, derefGroupID(groupID), a)
}
