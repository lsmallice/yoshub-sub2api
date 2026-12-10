package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
)

type AccountIPv6RotationConfig struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	ProxyMode       string `json:"proxy_mode"`
}

func (c *AccountIPv6RotationConfig) validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 10080 {
		return infraerrors.BadRequest("IPV6_ROTATION_INVALID", "IPv6 自动切换间隔须为 1–10080 的整数分钟")
	}
	switch c.ProxyMode {
	case "ovh_ipv6", "ovh_ipv6_backup", "ovh_ipv6_next", "ovh_ipv6_same_pool":
		return nil
	default:
		return infraerrors.BadRequest("IPV6_ROTATION_INVALID", "IPv6 自动切换须选择主池、备用池、主备轮转或跟随初始 IP 池")
	}
}

type AccountIPv6RotationState struct {
	AccountIPv6RotationConfig
	SourcePool string `json:"source_pool,omitempty"`
}

type AccountIPv6Rotation struct {
	AccountID       int64
	RuleID          int64
	ProxyID         int64 // Zero means the account was delivered with a direct connection.
	ProxyMode       string
	SourcePool      string
	IntervalMinutes int
	NextAttemptAt   time.Time
}

type accountIPv6RotationRepository interface {
	ScheduleAccountIPv6Rotation(context.Context, AccountIPv6Rotation) error
	ConfigureAccountIPv6Rotation(context.Context, AccountIPv6Rotation) error
	GetAccountIPv6Rotation(context.Context, int64) (*AccountIPv6Rotation, error)
	ListDueAccountIPv6Rotations(context.Context, time.Time, int) ([]int64, error)
	GetAccountIPv6RotationForUpdate(context.Context, int64) (*AccountIPv6Rotation, error)
	CompleteAccountIPv6Rotation(context.Context, int64, int64, time.Time, time.Time) error
	DeferAccountIPv6Rotation(context.Context, int64, time.Time, time.Time, string) error
	DeleteAccountIPv6Rotation(context.Context, int64) error
}

func needsIPv6RotationTransaction(ctx context.Context, c *AccountIPv6RotationConfig) bool {
	return c != nil && c.Enabled && dbent.TxFromContext(ctx) == nil
}

func (s *adminServiceImpl) scheduleAccountIPv6Rotation(ctx context.Context, a *Account, c *AccountIPv6RotationConfig) error {
	if c == nil || !c.Enabled {
		return nil
	}
	if err := c.validate(); err != nil {
		return err
	}
	ruleID, ok := ovhipv6.RefillRule(ctx)
	if !ok || !a.IsOpenAIOAuth() || a.IsShadow() {
		return errors.New("IPv6 自动切换仅用于补号推送账号")
	}
	repo, ok := s.accountRepo.(accountIPv6RotationRepository)
	if !ok || dbent.TxFromContext(ctx) == nil {
		return errors.New("IPv6 自动切换存储不可用")
	}
	pool, err := s.accountIPv6RotationSourcePool(ctx, a, c)
	if err != nil {
		return err
	}
	return repo.ScheduleAccountIPv6Rotation(ctx, AccountIPv6Rotation{
		AccountID: a.ID, RuleID: ruleID, ProxyID: rotationProxyID(a),
		ProxyMode: c.ProxyMode, SourcePool: pool, IntervalMinutes: c.IntervalMinutes,
		NextAttemptAt: time.Now().Add(time.Duration(c.IntervalMinutes) * time.Minute),
	})
}

func (s *adminServiceImpl) accountIPv6RotationSourcePool(ctx context.Context, a *Account, c *AccountIPv6RotationConfig) (string, error) {
	if c.ProxyMode != "ovh_ipv6_same_pool" {
		return "", nil
	}
	lookup, ok := s.proxyRepo.(interface {
		ManagedIPv6Details(context.Context, []int64) (map[int64]ManagedIPv6Binding, error)
	})
	if ok && a.ProxyID != nil {
		details, err := lookup.ManagedIPv6Details(ctx, []int64{*a.ProxyID})
		if err != nil {
			return "", err
		}
		if detail, found := details[*a.ProxyID]; found && (detail.Pool == "primary" || detail.Pool == "backup") && detail.State == "bound" {
			return detail.Pool, nil
		}
	}
	return "", infraerrors.BadRequest("IPV6_ROTATION_POOL_REQUIRED", "跟随初始 IP 池需要账号绑定主池或备用池的独占 IPv6，请先选择领取 IPv6")
}

// Only account detail reads load the timer; scheduler and list queries stay unchanged.
func (s *adminServiceImpl) attachAccountIPv6Rotation(ctx context.Context, a *Account) error {
	if a == nil || !a.IsOpenAIOAuth() || a.IsShadow() {
		return nil
	}
	repo, ok := s.accountRepo.(accountIPv6RotationRepository)
	if !ok {
		return nil
	}
	job, err := repo.GetAccountIPv6Rotation(ctx, a.ID)
	if err != nil {
		return err
	}
	a.IPv6Rotation = &AccountIPv6RotationState{AccountIPv6RotationConfig: AccountIPv6RotationConfig{IntervalMinutes: 20, ProxyMode: "ovh_ipv6_same_pool"}}
	if job != nil && job.ProxyID == rotationProxyID(a) {
		a.IPv6Rotation = &AccountIPv6RotationState{AccountIPv6RotationConfig: AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: job.IntervalMinutes, ProxyMode: job.ProxyMode}, SourcePool: job.SourcePool}
	}
	return nil
}

// Apply explicit edits atomically with proxy changes. Omitted policy fields and
// identical saves never restart a timer; changing the proxy while keeping the
// switch enabled starts a new interval using the newly saved binding.
func (s *adminServiceImpl) updateAccountIPv6Rotation(ctx context.Context, id int64, input *UpdateAccountInput) (*Account, error) {
	if adminaccess.RestrictedFromContext(ctx) != nil {
		return nil, infraerrors.Forbidden("IPV6_ROTATION_FORBIDDEN", "自动切换 IPv6 仅限完整管理员设置")
	}
	if err := input.IPv6Rotation.validate(); err != nil {
		return nil, err
	}
	repo, ok := s.accountRepo.(accountIPv6RotationRepository)
	if !ok {
		return nil, errors.New("IPv6 自动切换存储不可用")
	}
	run := func(txctx context.Context) (*Account, error) {
		safe := *input
		safe.IPv6Rotation = nil
		a, err := s.UpdateAccount(txctx, id, &safe)
		if err != nil {
			return nil, err
		}
		c := input.IPv6Rotation
		if c.Enabled && (!a.IsOpenAIOAuth() || a.IsShadow()) {
			return nil, infraerrors.BadRequest("IPV6_ROTATION_ACCOUNT", "自动切换 IPv6 仅支持非影子 OpenAI OAuth 账号")
		}
		job, err := repo.GetAccountIPv6RotationForUpdate(txctx, id)
		if err != nil {
			return nil, err
		}
		if !c.Enabled {
			err = repo.DeleteAccountIPv6Rotation(txctx, id)
		} else if job == nil || job.ProxyID != rotationProxyID(a) || job.ProxyMode != c.ProxyMode || job.IntervalMinutes != c.IntervalMinutes {
			pool, poolErr := s.accountIPv6RotationSourcePool(txctx, a, c)
			if poolErr != nil {
				return nil, poolErr
			}
			var ruleID int64
			if job != nil {
				ruleID = job.RuleID
				if job.ProxyMode == c.ProxyMode && job.ProxyID == rotationProxyID(a) {
					pool = job.SourcePool
				}
			}
			err = repo.ConfigureAccountIPv6Rotation(txctx, AccountIPv6Rotation{AccountID: id, RuleID: ruleID, ProxyID: rotationProxyID(a), ProxyMode: c.ProxyMode, SourcePool: pool, IntervalMinutes: c.IntervalMinutes, NextAttemptAt: time.Now().Add(time.Duration(c.IntervalMinutes) * time.Minute)})
		}
		if err != nil {
			return nil, err
		}
		return a, s.attachAccountIPv6Rotation(txctx, a)
	}
	if dbent.TxFromContext(ctx) != nil {
		return run(ctx)
	}
	return s.scopedAdminTransaction(ctx, id, false, run)
}

func rotationProxyID(a *Account) int64 {
	if a.ProxyID == nil {
		return 0
	}
	return *a.ProxyID
}

// RotateRefillAccountIPv6 rechecks the durable deadline under the account lock.
// Allocation, old-address retirement and timer advancement commit together.
func (s *adminServiceImpl) RotateRefillAccountIPv6(ctx context.Context, id int64, now time.Time) (bool, error) {
	repo, ok := s.accountRepo.(accountIPv6RotationRepository)
	if !ok {
		return false, errors.New("IPv6 自动切换存储不可用")
	}
	rotated := false
	_, err := s.scopedAdminTransaction(ctx, id, false, func(txctx context.Context) (*Account, error) {
		job, err := repo.GetAccountIPv6RotationForUpdate(txctx, id)
		if err != nil || job == nil || job.NextAttemptAt.After(now) {
			return nil, err
		}
		if current := time.Now(); current.After(now) {
			now = current
		}
		a, err := s.accountRepo.GetByID(txctx, id)
		if errors.Is(err, ErrAccountNotFound) {
			return nil, repo.DeleteAccountIPv6Rotation(txctx, id)
		}
		if err != nil {
			return nil, err
		}
		// A manual proxy change cancels this account's automatic policy.
		if !a.IsOpenAIOAuth() || a.IsShadow() || rotationProxyID(a) != job.ProxyID {
			return a, repo.DeleteAccountIPv6Rotation(txctx, id)
		}
		if !accountIPv6RotationEligible(a, now) {
			return a, repo.DeferAccountIPv6Rotation(txctx, id, now, now.Add(time.Minute), "")
		}
		c := &AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: job.IntervalMinutes, ProxyMode: job.ProxyMode}
		if err := c.validate(); err != nil {
			return nil, err
		}
		allocationCtx := ovhipv6.AccountRotation(txctx)
		if job.RuleID > 0 {
			allocationCtx = ovhipv6.ForRefillRule(allocationCtx, job.RuleID)
		}
		input := &UpdateAccountInput{ProxyMode: job.ProxyMode}
		if job.ProxyMode == "ovh_ipv6_same_pool" {
			allocator, ok := s.proxyRepo.(interface {
				SelectAccountIPv6RotationProxy(context.Context, string) (int64, error)
			})
			if !ok {
				return nil, errors.New("IPv6 同池分配不可用")
			}
			proxyID, err := allocator.SelectAccountIPv6RotationProxy(allocationCtx, job.SourcePool)
			if err != nil {
				return nil, err
			}
			input = &UpdateAccountInput{ProxyID: &proxyID}
		}
		updated, err := s.UpdateAccount(allocationCtx, id, input)
		if err != nil {
			return nil, err
		}
		// Never replay missed intervals after downtime. Count the next interval
		// from this switch, including time spent obtaining the new address.
		completed := time.Now()
		if completed.Before(now) {
			completed = now
		}
		next := completed.Add(time.Duration(job.IntervalMinutes) * time.Minute)
		if err := repo.CompleteAccountIPv6Rotation(txctx, id, rotationProxyID(updated), completed, next); err != nil {
			return nil, err
		}
		rotated = true
		return updated, nil
	})
	return rotated && err == nil, err
}

func accountIPv6RotationEligible(a *Account, now time.Time) bool {
	if a == nil || !a.IsOpenAIOAuth() || a.IsShadow() || !a.IsActive() || !a.Schedulable {
		return false
	}
	if deadline := a.SchedulingExpiresAt(); deadline != nil && !deadline.After(now) {
		return false
	}
	// Do not consume addresses after the supplier has reclaimed the account,
	// even if a local grace or health-duration deadline is later.
	if deadline, _ := a.SourceExpiresAt(); deadline != nil && !deadline.After(now) {
		return false
	}
	return true
}

// Independent of purchasing, push switches and supplier requests. Stopping
// automatic refill must not stop an already delivered account's saved timer.
func (s *AccountRefillService) runAccountIPv6Rotations(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		s.tickAccountIPv6Rotations(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *AccountRefillService) tickAccountIPv6Rotations(ctx context.Context) {
	repo, ok := s.accounts.(accountIPv6RotationRepository)
	if !ok {
		return
	}
	admin, ok := s.admin.(interface {
		RotateRefillAccountIPv6(context.Context, int64, time.Time) (bool, error)
	})
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ids, err := repo.ListDueAccountIPv6Rotations(ctx, time.Now(), 100)
	if err != nil {
		slog.Warn("account_ipv6_rotation_scan_failed")
		return
	}
	jobs := make(chan int64, len(ids))
	for _, id := range ids {
		jobs <- id
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(4, len(ids)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				if ctx.Err() != nil {
					return
				}
				now := time.Now()
				attemptCtx, stop := context.WithTimeout(ctx, 10*time.Second)
				rotated, err := admin.RotateRefillAccountIPv6(attemptCtx, id, now)
				stop()
				if err != nil {
					// A later success wins over an older failed worker's retry.
					if retryErr := repo.DeferAccountIPv6Rotation(ctx, id, now, time.Now().Add(time.Minute), "IPv6 领取或切换失败，保留原代理，稍后重试"); retryErr != nil {
						slog.Warn("account_ipv6_rotation_retry_failed", "account_id", id)
					}
					slog.Warn("account_ipv6_rotation_failed", "account_id", id)
				} else if rotated {
					slog.Info("account_ipv6_rotated", "account_id", id)
				}
			}
		}()
	}
	wg.Wait()
}
