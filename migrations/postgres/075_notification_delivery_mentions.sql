-- Idempotent PostgreSQL counterpart of migrations/075_notification_delivery_mentions.sql
-- (upstream 056_notification_delivery_mentions): the members a WeCom group
-- webhook delivery @-mentions. NULL reminds nobody.
--
-- Optional: startup AutoMigrate adds the same column.
--   docker compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U loopforge -d loopforge < migrations/postgres/075_notification_delivery_mentions.sql

ALTER TABLE IF EXISTS notification_deliveries ADD COLUMN IF NOT EXISTS mentions TEXT;
