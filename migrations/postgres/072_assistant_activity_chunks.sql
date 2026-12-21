-- Idempotent PostgreSQL counterpart of migrations/072_assistant_activity_chunks.sql
-- (upstream 054): paged chat activity traces, one row per chunk, with the
-- dispatch IDs a chunk mentions so a subagent's page can skip the rest.
--
-- Optional: startup AutoMigrate creates the same table.
--   docker compose exec -T postgres psql -X -v ON_ERROR_STOP=1 -U loopforge -d loopforge < migrations/postgres/072_assistant_activity_chunks.sql

CREATE TABLE IF NOT EXISTS assistant_activity_chunks (
  session_id   VARCHAR(64) NOT NULL,
  trace_ref    VARCHAR(64) NOT NULL,
  chunk_no     BIGINT NOT NULL,
  payload      BYTEA NOT NULL,
  dispatch_ids JSONB NOT NULL,
  PRIMARY KEY (session_id, trace_ref, chunk_no)
);
