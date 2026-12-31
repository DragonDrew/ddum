-- wait_days holds new versions back until they are that old, and
-- watch_hours keeps an eye on updated containers.

-- +goose Up
ALTER TABLE policies ADD COLUMN wait_days INTEGER;
ALTER TABLE policies ADD COLUMN watch_hours INTEGER;
-- When the container's current run of unannounced versions began: a newer
-- version restarts the wait, but not forever.
ALTER TABLE updates ADD COLUMN wait_since TEXT;
ALTER TABLE containers ADD COLUMN restart_count INTEGER NOT NULL DEFAULT 0;

CREATE TABLE watches (
  id TEXT PRIMARY KEY,
  operation_id TEXT NOT NULL REFERENCES operations(id),
  container_id TEXT NOT NULL REFERENCES containers(id),
  docker_id TEXT,                              -- the container base_restarts belongs to
  base_restarts INTEGER NOT NULL DEFAULT 0,
  problem TEXT,                                -- what is wrong now, or what was reported
  problem_since TEXT,
  started_at TEXT NOT NULL,
  until TEXT NOT NULL,
  ended_at TEXT,
  alerted_at TEXT,
  logs TEXT,                                   -- its last log lines; NULL until the agent has answered
  UNIQUE (operation_id, container_id)
);
CREATE INDEX watches_open ON watches(container_id) WHERE ended_at IS NULL;
CREATE INDEX watches_logs ON watches(alerted_at) WHERE alerted_at IS NOT NULL AND logs IS NULL;

-- +goose Down
DROP TABLE watches;
ALTER TABLE containers DROP COLUMN restart_count;
ALTER TABLE updates DROP COLUMN wait_since;
ALTER TABLE policies DROP COLUMN watch_hours;
ALTER TABLE policies DROP COLUMN wait_days;
