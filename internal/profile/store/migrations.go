// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"fmt"
)

const migrationV1 = `
CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL);
INSERT INTO schema_version(version) SELECT 0 WHERE NOT EXISTS (SELECT 1 FROM schema_version);
CREATE TABLE IF NOT EXISTS profiles (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS assessments (
 id TEXT PRIMARY KEY, profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 instrument TEXT NOT NULL, source TEXT NOT NULL, assessed_at TEXT NOT NULL, imported_at TEXT NOT NULL,
 notes TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS dimension_readings (
 id TEXT PRIMARY KEY, profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 assessment_id TEXT REFERENCES assessments(id) ON DELETE SET NULL,
 dimension TEXT NOT NULL, axis TEXT NOT NULL CHECK(axis IN ('capacity','deployment')),
 provenance TEXT NOT NULL, value REAL NOT NULL, recorded_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS dimension_readings_lookup ON dimension_readings(profile_id, dimension, axis, recorded_at);
CREATE TABLE IF NOT EXISTS adaptation_settings (
 profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 adapter TEXT NOT NULL, key TEXT NOT NULL, value_json TEXT NOT NULL, user_override INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL, PRIMARY KEY(profile_id, adapter, key)
);
CREATE TABLE IF NOT EXISTS events (
 id INTEGER PRIMARY KEY AUTOINCREMENT, profile_id TEXT, task_id TEXT, type TEXT NOT NULL,
 source TEXT NOT NULL, occurred_at TEXT NOT NULL, data_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_type_time ON events(type, occurred_at);
CREATE TABLE IF NOT EXISTS routing_policy (
 signature TEXT NOT NULL, model TEXT NOT NULL, visits INTEGER NOT NULL DEFAULT 0,
 mean_reward REAL NOT NULL DEFAULT 0, reward_m2 REAL NOT NULL DEFAULT 0,
 failure_count INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL,
 PRIMARY KEY(signature, model)
);
UPDATE schema_version SET version=1;
`

const migrationV2 = `
CREATE TABLE IF NOT EXISTS projects (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT NOT NULL UNIQUE,
 status TEXT NOT NULL DEFAULT 'idle', pinned INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS swarm_runs (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 goal TEXT NOT NULL, status TEXT NOT NULL, started_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS swarm_runs_project_status ON swarm_runs(project_id,status,updated_at);
CREATE TABLE IF NOT EXISTS swarm_agents (
 id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES swarm_runs(id) ON DELETE CASCADE,
 name TEXT NOT NULL, role TEXT NOT NULL, status TEXT NOT NULL,
 summary TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS swarm_agents_run ON swarm_agents(run_id,updated_at);
`

const migrationV3 = `
CREATE TABLE IF NOT EXISTS work_items (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 title TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'queued', priority INTEGER NOT NULL DEFAULT 0,
 needs_user INTEGER NOT NULL DEFAULT 0, autonomous INTEGER NOT NULL DEFAULT 0,
 dependencies_json TEXT NOT NULL DEFAULT '[]', created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS work_items_project_status ON work_items(project_id,status,priority);
CREATE TABLE IF NOT EXISTS workload_snapshots (
 id INTEGER PRIMARY KEY AUTOINCREMENT, profile_id TEXT NOT NULL,
 tier TEXT NOT NULL, coordination_load INTEGER NOT NULL, signals_json TEXT NOT NULL,
 reasons_json TEXT NOT NULL, recorded_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS workload_snapshots_profile_time ON workload_snapshots(profile_id,recorded_at);
`

const migrationV4 = `
CREATE TABLE IF NOT EXISTS portfolio_preferences (
 profile_id TEXT PRIMARY KEY, protect_focus INTEGER NOT NULL DEFAULT 0,
 max_active_projects INTEGER NOT NULL DEFAULT 0, current_project_id TEXT NOT NULL DEFAULT '',
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS handoff_packets (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 from_work_item_id TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '',
 open_decision TEXT NOT NULL DEFAULT '', resume_action TEXT NOT NULL,
 status TEXT NOT NULL DEFAULT 'ready', created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS handoff_packets_project_status ON handoff_packets(project_id,status,updated_at);
`

const migrationV5 = `
ALTER TABLE portfolio_preferences ADD COLUMN workspace_mode TEXT NOT NULL DEFAULT 'adaptive';
ALTER TABLE portfolio_preferences ADD COLUMN visible_lanes INTEGER NOT NULL DEFAULT 0;
`

const migrationV6 = `
ALTER TABLE portfolio_preferences ADD COLUMN attention_aperture TEXT NOT NULL DEFAULT 'adaptive';
ALTER TABLE portfolio_preferences ADD COLUMN memory_anchor INTEGER NOT NULL DEFAULT 1;
ALTER TABLE portfolio_preferences ADD COLUMN time_anchors INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN first_step_support INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN switch_guard INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN reduce_motion INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN large_text INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN plain_language INTEGER NOT NULL DEFAULT 1;
ALTER TABLE portfolio_preferences ADD COLUMN capture_shelf INTEGER NOT NULL DEFAULT 1;
`

const migrationV7 = `
ALTER TABLE portfolio_preferences ADD COLUMN quiet_status INTEGER NOT NULL DEFAULT 0;
ALTER TABLE portfolio_preferences ADD COLUMN emphasize_verification INTEGER NOT NULL DEFAULT 1;
`

const migrationV8 = `
ALTER TABLE swarm_runs ADD COLUMN provider TEXT NOT NULL DEFAULT '';
`

// migrationV9 adds the adaptation-telemetry table (M8): per-run intervention and
// outcome records the "is this helping?" aggregation reads.
const migrationV9 = `
CREATE TABLE IF NOT EXISTS interventions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  profile_id TEXT NOT NULL,
  session_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  label TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  occurred_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_interventions_profile ON interventions(profile_id, id);
`

// migrationV10 adds persisted router (bandit) state, keyed by a caller-chosen
// scope id, storing the learned snapshot as JSON.
const migrationV10 = `
CREATE TABLE IF NOT EXISTS router_state (
  scope TEXT PRIMARY KEY,
  snapshot_json TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
`

// migrationV11 accumulates raw battery metrics per run (M6), the substrate for
// data-derived capacity norms that will replace the placeholder linear bounds.
const migrationV11 = `
CREATE TABLE IF NOT EXISTS battery_samples (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  profile_id TEXT NOT NULL,
  task_id TEXT NOT NULL,
  metric TEXT NOT NULL,
  value REAL NOT NULL,
  recorded_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_battery_samples ON battery_samples(profile_id, task_id, metric);
`

// migrationV12 repairs connector-projected run goals written before the goal
// became a stable session label: those rows carry a per-event tool or event
// name ("Bash") that the desktop shows as the workspace headline. Connector
// runs are identified by the ingest id prefix; runs started with an explicit
// goal keep it.
const migrationV12 = `
UPDATE swarm_runs SET goal = provider || ' session'
 WHERE id LIKE 'run-%' AND provider != '' AND goal NOT LIKE '% session';
`

// migrationV13 removes phantom projects minted before connector ingestion
// walked up to the repository root: a hook firing from repo/docs/x created an
// "x" project nested inside the real one. Rows cascade to their swarm runs and
// work items.
const migrationV13 = `
DELETE FROM projects WHERE EXISTS (
  SELECT 1 FROM projects parent
   WHERE parent.id != projects.id
     AND projects.path LIKE parent.path || '/%'
);
`

// migrationV14 clears preference pointers left dangling by v13's phantom-
// project removal: a current_project_id referencing a deleted project made the
// next project switch fail its foreign-key check.
const migrationV14 = `
UPDATE portfolio_preferences SET current_project_id=''
 WHERE current_project_id != ''
   AND current_project_id NOT IN (SELECT id FROM projects);
`

// migrationV15 adds interactive chat sessions: one row per session plus an
// ordered transcript. Messages are stored as opaque JSON so the store stays
// independent of the engine's message type.
const migrationV15 = `
CREATE TABLE IF NOT EXISTS chat_sessions (
  id TEXT PRIMARY KEY,
  profile_id TEXT NOT NULL,
  workspace TEXT NOT NULL,
  title TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS chat_messages (
  session_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  role TEXT NOT NULL,
  payload TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (session_id, seq)
);
CREATE INDEX IF NOT EXISTS chat_sessions_updated ON chat_sessions(profile_id, updated_at);
`

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migration: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("store: read version: %w", err)
	}
	if version < 1 {
		if _, err := tx.ExecContext(ctx, migrationV1); err != nil {
			return fmt.Errorf("store: migrate v1: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=1"); err != nil {
			return fmt.Errorf("store: set version: %w", err)
		}
	}
	if version < 2 {
		if _, err := tx.ExecContext(ctx, migrationV2); err != nil {
			return fmt.Errorf("store: migrate v2: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=2"); err != nil {
			return fmt.Errorf("store: set version 2: %w", err)
		}
	}
	if version < 3 {
		if _, err := tx.ExecContext(ctx, migrationV3); err != nil {
			return fmt.Errorf("store: migrate v3: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=3"); err != nil {
			return fmt.Errorf("store: set version 3: %w", err)
		}
	}
	if version < 4 {
		if _, err := tx.ExecContext(ctx, migrationV4); err != nil {
			return fmt.Errorf("store: migrate v4: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=4"); err != nil {
			return fmt.Errorf("store: set version 4: %w", err)
		}
	}
	if version < 5 {
		if _, err := tx.ExecContext(ctx, migrationV5); err != nil {
			return fmt.Errorf("store: migrate v5: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=5"); err != nil {
			return fmt.Errorf("store: set version 5: %w", err)
		}
	}
	if version < 6 {
		if _, err := tx.ExecContext(ctx, migrationV6); err != nil {
			return fmt.Errorf("store: migrate v6: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=6"); err != nil {
			return fmt.Errorf("store: set version 6: %w", err)
		}
	}
	if version < 7 {
		if _, err := tx.ExecContext(ctx, migrationV7); err != nil {
			return fmt.Errorf("store: migrate v7: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=7"); err != nil {
			return fmt.Errorf("store: set version 7: %w", err)
		}
	}
	if version < 8 {
		if _, err := tx.ExecContext(ctx, migrationV8); err != nil {
			return fmt.Errorf("store: migrate v8: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=8"); err != nil {
			return fmt.Errorf("store: set version 8: %w", err)
		}
	}
	if version < 9 {
		if _, err := tx.ExecContext(ctx, migrationV9); err != nil {
			return fmt.Errorf("store: migrate v9: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=9"); err != nil {
			return fmt.Errorf("store: set version 9: %w", err)
		}
	}
	if version < 10 {
		if _, err := tx.ExecContext(ctx, migrationV10); err != nil {
			return fmt.Errorf("store: migrate v10: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=10"); err != nil {
			return fmt.Errorf("store: set version 10: %w", err)
		}
	}
	if version < 11 {
		if _, err := tx.ExecContext(ctx, migrationV11); err != nil {
			return fmt.Errorf("store: migrate v11: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=11"); err != nil {
			return fmt.Errorf("store: set version 11: %w", err)
		}
	}
	if version < 12 {
		if _, err := tx.ExecContext(ctx, migrationV12); err != nil {
			return fmt.Errorf("store: migrate v12: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=12"); err != nil {
			return fmt.Errorf("store: set version 12: %w", err)
		}
	}
	if version < 13 {
		if _, err := tx.ExecContext(ctx, migrationV13); err != nil {
			return fmt.Errorf("store: migrate v13: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=13"); err != nil {
			return fmt.Errorf("store: set version 13: %w", err)
		}
	}
	if version < 14 {
		if _, err := tx.ExecContext(ctx, migrationV14); err != nil {
			return fmt.Errorf("store: migrate v14: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=14"); err != nil {
			return fmt.Errorf("store: set version 14: %w", err)
		}
	}
	if version < 15 {
		if _, err := tx.ExecContext(ctx, migrationV15); err != nil {
			return fmt.Errorf("store: migrate v15: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version=15"); err != nil {
			return fmt.Errorf("store: set version 15: %w", err)
		}
	}
	if version > 15 {
		return fmt.Errorf("store: database version %d is newer than supported version 15", version)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migration: %w", err)
	}
	return nil
}
