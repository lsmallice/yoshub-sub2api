-- One durable timer per delivered account. Keep it outside account.extra so
-- credential refreshes, imports and stale edit forms cannot restart the timer.
CREATE TABLE IF NOT EXISTS account_ipv6_rotations (
    account_id BIGINT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    rule_id BIGINT NOT NULL,
    proxy_mode TEXT NOT NULL CHECK (proxy_mode IN ('ovh_ipv6', 'ovh_ipv6_backup', 'ovh_ipv6_next')),
    interval_minutes INTEGER NOT NULL CHECK (interval_minutes BETWEEN 1 AND 10080),
    proxy_id BIGINT NOT NULL,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_rotated_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS account_ipv6_rotations_due_idx
    ON account_ipv6_rotations(next_attempt_at, account_id);
