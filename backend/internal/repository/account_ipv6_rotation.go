package repository

import (
	"context"
	"errors"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) ScheduleAccountIPv6Rotation(ctx context.Context, job service.AccountIPv6Rotation) error {
	if dbent.TxFromContext(ctx) == nil {
		return errors.New("IPv6 rotation scheduling requires an account transaction")
	}
	_, err := r.accountTransactionScope(ctx).sql.ExecContext(ctx, `INSERT INTO account_ipv6_rotations
		(account_id,rule_id,proxy_mode,interval_minutes,proxy_id,next_attempt_at,source_pool)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(account_id) DO NOTHING`,
		job.AccountID, job.RuleID, job.ProxyMode, job.IntervalMinutes, job.ProxyID, job.NextAttemptAt, job.SourcePool)
	return err
}

func (r *accountRepository) ConfigureAccountIPv6Rotation(ctx context.Context, job service.AccountIPv6Rotation) error {
	if dbent.TxFromContext(ctx) == nil {
		return errors.New("IPv6 rotation configuration requires an account transaction")
	}
	_, err := r.accountTransactionScope(ctx).sql.ExecContext(ctx, `INSERT INTO account_ipv6_rotations
		(account_id,rule_id,proxy_mode,interval_minutes,proxy_id,next_attempt_at,source_pool)
		VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(account_id) DO UPDATE SET
		rule_id=EXCLUDED.rule_id,proxy_mode=EXCLUDED.proxy_mode,interval_minutes=EXCLUDED.interval_minutes,
		proxy_id=EXCLUDED.proxy_id,next_attempt_at=EXCLUDED.next_attempt_at,source_pool=EXCLUDED.source_pool,
		last_error=''`, job.AccountID, job.RuleID, job.ProxyMode, job.IntervalMinutes, job.ProxyID, job.NextAttemptAt, job.SourcePool)
	return err
}

func (r *accountRepository) ListDueAccountIPv6Rotations(ctx context.Context, now time.Time, limit int) ([]int64, error) {
	// Park paused/expired timers without rewriting them every minute. A large
	// historical pool must not fill the batch and starve live accounts. Retain
	// invalid/deleted bindings in this scan so the worker can remove their timer.
	sourceExpiry := "CASE WHEN a.extra->>'" + service.AccountSourceExpiryOriginExtraKey + "'='supplier_pending' THEN a.expires_at ELSE COALESCE(" + accountSourceExpirySQL("a.extra") + ",a.expires_at) END"
	rows, err := r.sql.QueryContext(ctx, `SELECT timer.account_id FROM account_ipv6_rotations timer
		JOIN accounts a ON a.id=timer.account_id
		WHERE timer.next_attempt_at <= $1 AND (
			a.deleted_at IS NOT NULL OR a.platform <> 'openai' OR a.type <> 'oauth'
			OR a.parent_account_id IS NOT NULL OR COALESCE(a.proxy_id,0) <> timer.proxy_id
			OR (a.status='active' AND a.schedulable
				AND COALESCE(`+aliasedAccountSchedulingExpirySQL("a")+`, 'infinity'::timestamptz) > $1
				AND COALESCE((`+sourceExpiry+`), 'infinity'::timestamptz) > $1))
		ORDER BY timer.next_attempt_at,timer.account_id LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *accountRepository) GetAccountIPv6RotationForUpdate(ctx context.Context, id int64) (*service.AccountIPv6Rotation, error) {
	if dbent.TxFromContext(ctx) == nil {
		return nil, errors.New("IPv6 rotation requires an account transaction")
	}
	return r.getAccountIPv6Rotation(ctx, id, " FOR UPDATE")
}

func (r *accountRepository) GetAccountIPv6Rotation(ctx context.Context, id int64) (*service.AccountIPv6Rotation, error) {
	return r.getAccountIPv6Rotation(ctx, id, "")
}

func (r *accountRepository) getAccountIPv6Rotation(ctx context.Context, id int64, lock string) (*service.AccountIPv6Rotation, error) {
	rows, err := r.accountTransactionScope(ctx).sql.QueryContext(ctx, `SELECT account_id,rule_id,proxy_mode,interval_minutes,proxy_id,next_attempt_at,source_pool
		FROM account_ipv6_rotations WHERE account_id=$1`+lock, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	job := &service.AccountIPv6Rotation{}
	err = rows.Scan(&job.AccountID, &job.RuleID, &job.ProxyMode, &job.IntervalMinutes, &job.ProxyID, &job.NextAttemptAt, &job.SourcePool)
	return job, err
}

func (r *accountRepository) CompleteAccountIPv6Rotation(ctx context.Context, id, proxyID int64, rotatedAt, next time.Time) error {
	if dbent.TxFromContext(ctx) == nil {
		return errors.New("IPv6 rotation completion requires an account transaction")
	}
	_, err := r.accountTransactionScope(ctx).sql.ExecContext(ctx, `UPDATE account_ipv6_rotations
		SET proxy_id=$2,last_rotated_at=$3,next_attempt_at=$4,last_error='' WHERE account_id=$1`, id, proxyID, rotatedAt, next)
	return err
}

func (r *accountRepository) DeferAccountIPv6Rotation(ctx context.Context, id int64, due, next time.Time, message string) error {
	_, err := r.accountTransactionScope(ctx).sql.ExecContext(ctx, `UPDATE account_ipv6_rotations
		SET next_attempt_at=$3,last_error=$4 WHERE account_id=$1 AND next_attempt_at <= $2`, id, due, next, message)
	return err
}

func (r *accountRepository) DeleteAccountIPv6Rotation(ctx context.Context, id int64) error {
	_, err := r.accountTransactionScope(ctx).sql.ExecContext(ctx, "DELETE FROM account_ipv6_rotations WHERE account_id=$1", id)
	return err
}
