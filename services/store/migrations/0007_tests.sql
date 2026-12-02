-- Phase 2: per-stage test results, and the stage a human decision was made at.
--   decisions.stage: 'ai' (needs_human), 'final' (after tests passed) or 'tests' (Pandora closing a PR whose tests failed)
CREATE TABLE test_stages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id INTEGER NOT NULL REFERENCES runs(id),
  name TEXT NOT NULL,                      -- smoke | basic | feature
  status TEXT NOT NULL,                    -- running | passed | failed | skipped | error
  detail TEXT NOT NULL DEFAULT '',         -- short log tail / reason
  duration_ms INTEGER NOT NULL DEFAULT 0,
  started_at TEXT NOT NULL,
  finished_at TEXT NOT NULL DEFAULT '',
  UNIQUE (run_id, name)
);
ALTER TABLE decisions ADD COLUMN stage TEXT NOT NULL DEFAULT 'ai';
