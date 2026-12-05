-- Purge: an operation that removes rollback images a host can no
-- longer use. It belongs to a host, not a stack or group, and a purge run is
-- one per-host operation for every host, reported together.

-- SQLite cannot change a CHECK constraint, so operations is rebuilt the way
-- SQLite documents for a table other tables reference: with foreign keys off,
-- which can only change outside a transaction, so this migration opens its
-- own. The bot's writer is one long-lived connection, so every statement runs
-- on it. TestMigration9KeepsOperations checks the references afterwards.
-- +goose NO TRANSACTION

-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN IMMEDIATE;

CREATE TABLE operations_new (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('deploy','rollback','purge')),
  agent_id TEXT NOT NULL REFERENCES agents(id),
  host_id TEXT NOT NULL REFERENCES hosts(id),
  scope_type TEXT NOT NULL CHECK (scope_type IN ('stack','group','host')),
  scope_id TEXT NOT NULL,
  original_operation_id TEXT REFERENCES operations(id),
  payload_json TEXT NOT NULL CHECK (json_valid(payload_json)),
  state TEXT NOT NULL CHECK (state IN ('queued','dispatched','accepted','running','verifying',
        'succeeded','failed','partially_failed','interrupted','expired','cancelled')),
  attempt INTEGER NOT NULL DEFAULT 0,
  lease_expires_at TEXT,
  expires_at TEXT NOT NULL,
  initiator_kind TEXT NOT NULL CHECK (initiator_kind IN ('user','policy')),
  initiator_discord_id TEXT,
  result_json TEXT CHECK (result_json IS NULL OR json_valid(result_json)),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  finished_at TEXT,
  not_before TEXT
);

INSERT INTO operations_new (id, kind, agent_id, host_id, scope_type, scope_id, original_operation_id, payload_json, state,
  attempt, lease_expires_at, expires_at, initiator_kind, initiator_discord_id, result_json, created_at, updated_at,
  finished_at, not_before)
SELECT id, kind, agent_id, host_id, scope_type, scope_id, original_operation_id, payload_json, state,
  attempt, lease_expires_at, expires_at, initiator_kind, initiator_discord_id, result_json, created_at, updated_at,
  finished_at, not_before FROM operations;

DROP TABLE operations;
ALTER TABLE operations_new RENAME TO operations;
CREATE INDEX operations_host_state ON operations(host_id, state);
CREATE INDEX operations_state_lease ON operations(state, lease_expires_at);

-- One purge across every host: when and why it started, and when its report
-- was posted (NULL until every host's operation has finished).
CREATE TABLE purge_runs (
  id TEXT PRIMARY KEY,
  initiator_kind TEXT NOT NULL CHECK (initiator_kind IN ('user','policy')),
  initiator_discord_id TEXT,
  skipped_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(skipped_json)),
  created_at TEXT NOT NULL,
  reported_at TEXT
);

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
DELETE FROM operations WHERE kind = 'purge';
DROP TABLE purge_runs;
