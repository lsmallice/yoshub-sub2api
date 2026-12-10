-- Operator probes have no customer or API key. Keep them outside billing logs.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '30s';
CREATE TABLE IF NOT EXISTS account_probe_usage (
    request_id VARCHAR(64) PRIMARY KEY,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    group_id BIGINT,
    model VARCHAR(100) NOT NULL,
    upstream_model VARCHAR(100) NOT NULL,
    input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cache_creation_tokens = 0),
    total_cost NUMERIC(30,12) NOT NULL DEFAULT 0,
    account_stats_cost NUMERIC(30,12),
    account_rate_multiplier NUMERIC(20,8) NOT NULL DEFAULT 1,
    actual_cost NUMERIC(30,12) NOT NULL DEFAULT 0 CHECK (actual_cost = 0),
    duration_ms INTEGER NOT NULL DEFAULT 0,
    upstream_endpoint VARCHAR(100) NOT NULL,
    upstream_status INTEGER NOT NULL DEFAULT 0,
    completed BOOLEAN NOT NULL DEFAULT FALSE,
    service_tier VARCHAR(50) NOT NULL DEFAULT '',
    reasoning_effort VARCHAR(50) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS account_probe_usage_account_created_idx ON account_probe_usage(account_id, created_at);

-- Reuse the same transactional lifetime accumulator; deduped inserts add zero.
DROP TRIGGER IF EXISTS account_probe_usage_lifetime_insert ON account_probe_usage;
CREATE TRIGGER account_probe_usage_lifetime_insert AFTER INSERT ON account_probe_usage
REFERENCING NEW TABLE AS lifetime_inserted FOR EACH STATEMENT
EXECUTE FUNCTION accumulate_account_lifetime_stats_insert();

-- Only account statistics read this view. Customer bills/dashboard/logs retain
-- usage_logs as their source. No test prompt or generated text is stored.
CREATE OR REPLACE VIEW account_usage_stats_source AS
SELECT account_id, group_id, model, requested_model, upstream_model,
       input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens,
       total_cost, account_stats_cost, account_rate_multiplier, actual_cost,
       duration_ms, inbound_endpoint, upstream_endpoint, created_at,
       user_id, api_key_id, request_type, stream, billing_type, billing_mode,
       image_count, upstream_model_mismatch, native_compaction_v2
FROM usage_logs
UNION ALL
SELECT account_id, group_id, model, model, upstream_model,
       input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens,
       total_cost, account_stats_cost, account_rate_multiplier, actual_cost,
       duration_ms, '/internal/risk-probe', upstream_endpoint, created_at,
       NULL::BIGINT, NULL::BIGINT, 2::SMALLINT, TRUE, NULL::SMALLINT, 'token',
       0, NULL::BOOLEAN, FALSE
FROM account_probe_usage;
