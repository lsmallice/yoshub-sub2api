-- Additive, nullable metadata: historical rows and older application instances
-- keep their original billing values throughout a rolling deployment.
SET LOCAL lock_timeout = '2s';
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS upstream_service_tier VARCHAR(32);
