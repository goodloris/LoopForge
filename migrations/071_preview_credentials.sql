-- 071: preview_environments.credential_id and deployed_by, the project
-- credential a compose preview deploy injected and the user who started it
-- (docs/proposals/compose-preview-environments.md §10). Existing rows get no
-- credential and no deployer. The conversation's choice is stored in the
-- assistant_sessions payload and needs no DDL.
-- Optional additive DDL: startup AutoMigrate adds the columns if missing.
-- PostgreSQL: migrations/postgres/071_preview_credentials.sql.
SET @preview_credential_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='preview_environments') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='preview_environments' AND column_name='credential_id') = 0,
 'ALTER TABLE preview_environments ADD COLUMN credential_id VARCHAR(64) NOT NULL DEFAULT ''''',
 'SELECT 1');
PREPARE preview_credential_stmt FROM @preview_credential_ddl;
EXECUTE preview_credential_stmt;
DEALLOCATE PREPARE preview_credential_stmt;
SET @preview_deployed_by_ddl = IF(
 (SELECT COUNT(*) FROM information_schema.tables
  WHERE table_schema=DATABASE() AND table_name='preview_environments') > 0
 AND (SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='preview_environments' AND column_name='deployed_by') = 0,
 'ALTER TABLE preview_environments ADD COLUMN deployed_by BIGINT NOT NULL DEFAULT 0',
 'SELECT 1');
PREPARE preview_deployed_by_stmt FROM @preview_deployed_by_ddl;
EXECUTE preview_deployed_by_stmt;
DEALLOCATE PREPARE preview_deployed_by_stmt;
