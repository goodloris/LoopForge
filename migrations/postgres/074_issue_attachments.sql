-- Idempotent PostgreSQL counterpart of migrations/074_issue_attachments.sql
-- (upstream 056_issue_attachments): files attached to a requirement, and the
-- copy of a requirement's images and attachments a run keeps (legacy_image
-- tells the two sources apart).
--
-- Optional: startup AutoMigrate creates the same tables.
--   docker compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U loopforge -d loopforge < migrations/postgres/074_issue_attachments.sql

CREATE TABLE IF NOT EXISTS issue_attachments (
  issue_id   VARCHAR(64) NOT NULL,
  id         VARCHAR(32) NOT NULL,
  name       VARCHAR(255),
  kind       VARCHAR(16),
  media_type VARCHAR(128),
  size       BIGINT DEFAULT 0,
  data       BYTEA,
  position   BIGINT,
  PRIMARY KEY (issue_id, id)
);

CREATE TABLE IF NOT EXISTS run_issue_assets (
  run_id       VARCHAR(64) NOT NULL,
  id           VARCHAR(32) NOT NULL,
  legacy_image BOOLEAN NOT NULL,
  name         VARCHAR(255),
  kind         VARCHAR(16),
  media_type   VARCHAR(128),
  data         BYTEA,
  position     BIGINT,
  PRIMARY KEY (run_id, id, legacy_image)
);
