-- The host's two durable counters guarantee address non-reuse. This table
-- supplies only the recent, timestamped history shown to administrators.
CREATE INDEX IF NOT EXISTS yoshub_ipv6_retirements_pool_id
    ON yoshub_ovh_ipv6_retirements (pool, id DESC);

CREATE OR REPLACE FUNCTION yoshub_trim_ipv6_retirements(target_pool TEXT)
RETURNS VOID LANGUAGE sql AS $trim$
    DELETE FROM yoshub_ovh_ipv6_retirements
    WHERE pool = target_pool AND id <= (
        SELECT id FROM yoshub_ovh_ipv6_retirements
        WHERE pool = target_pool ORDER BY id DESC OFFSET 1000 LIMIT 1
    );
$trim$;

CREATE OR REPLACE FUNCTION yoshub_record_ipv6_retirement() RETURNS TRIGGER AS $retirement$
DECLARE
    target_pool TEXT;
BEGIN
    IF OLD.state = 'retiring' THEN
        target_pool := CASE WHEN OLD.lease_id LIKE 'backup:%' THEN 'backup' ELSE 'primary' END;
        -- Concurrent cleanups, including multi-pool transactions, take one lock.
        PERFORM pg_advisory_xact_lock(265, 1);
        INSERT INTO yoshub_ovh_ipv6_retirements(address, pool)
        VALUES (OLD.address, target_pool) ON CONFLICT(address) DO NOTHING;
        PERFORM yoshub_trim_ipv6_retirements(target_pool);
    END IF;
    RETURN OLD;
END;
$retirement$ LANGUAGE plpgsql;

SELECT yoshub_trim_ipv6_retirements('primary');
SELECT yoshub_trim_ipv6_retirements('backup');
