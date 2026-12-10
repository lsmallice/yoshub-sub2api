ALTER TABLE account_ipv6_rotations
    ADD COLUMN IF NOT EXISTS source_pool TEXT NOT NULL DEFAULT '';
ALTER TABLE account_ipv6_rotations
    DROP CONSTRAINT IF EXISTS account_ipv6_rotations_proxy_mode_check;
ALTER TABLE account_ipv6_rotations
    ADD CONSTRAINT account_ipv6_rotations_proxy_mode_check
    CHECK (proxy_mode IN ('ovh_ipv6', 'ovh_ipv6_backup', 'ovh_ipv6_next', 'ovh_ipv6_same_pool'));
ALTER TABLE account_ipv6_rotations
    ADD CONSTRAINT account_ipv6_rotations_source_pool_check
    CHECK (source_pool IN ('', 'primary', 'backup') AND
           (proxy_mode <> 'ovh_ipv6_same_pool' OR source_pool IN ('primary', 'backup')));
