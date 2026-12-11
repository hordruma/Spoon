// SPDX-License-Identifier: Apache-2.0
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hordruma/spoon/internal/orchestrator"
	"github.com/hordruma/spoon/internal/workload"
)

type WorkloadSnapshot struct {
	ProfileID  string
	Signals    workload.Signals
	Assessment workload.Assessment
	RecordedAt time.Time
}

func (s *Store) PutWorkItem(ctx context.Context, item orchestrator.WorkItem) error {
	if item.ID == "" || item.ProjectID == "" || item.Title == "" {
		return fmt.Errorf("work item id, project id, and title are required")
	}
	dependencies, err := json.Marshal(item.Dependencies)
	if err != nil {
		return fmt.Errorf("encode work item dependencies: %w", err)
	}
	if item.Status == "" {
		item.Status = "queued"
	}
	now := formatTime(time.Now().UTC())
	_, err = s.db.ExecContext(ctx, `INSERT INTO work_items(id,project_id,title,status,priority,needs_user,autonomous,dependencies_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET title=excluded.title,status=excluded.status,priority=excluded.priority,needs_user=excluded.needs_user,autonomous=excluded.autonomous,dependencies_json=excluded.dependencies_json,updated_at=excluded.updated_at`, item.ID, item.ProjectID, item.Title, item.Status, item.Priority, item.NeedsUser, item.Autonomous, string(dependencies), now, now)
	return err
}

func (s *Store) WorkItems(ctx context.Context) ([]orchestrator.WorkItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,title,status,priority,needs_user,autonomous,dependencies_json FROM work_items ORDER BY priority DESC,created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []orchestrator.WorkItem
	for rows.Next() {
		var item orchestrator.WorkItem
		var dependencies string
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Title, &item.Status, &item.Priority, &item.NeedsUser, &item.Autonomous, &dependencies); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(dependencies), &item.Dependencies); err != nil {
			return nil, fmt.Errorf("decode dependencies for %s: %w", item.ID, err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) ApplyWorkItemAction(ctx context.Context, id, action string) error {
	var status string
	var needsUser, autonomous bool
	switch action {
	case "bring_forward":
		status, needsUser, autonomous = "queued", true, false
	case "send_background":
		status, needsUser, autonomous = "running", false, true
	case "complete":
		status = "done"
	default:
		return fmt.Errorf("unsupported work item action %q", action)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE work_items SET status=?,needs_user=?,autonomous=?,updated_at=? WHERE id=?`, status, needsUser, autonomous, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("work item %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) PutWorkloadSnapshot(ctx context.Context, snapshot WorkloadSnapshot) error {
	if snapshot.ProfileID == "" {
		return fmt.Errorf("profile id is required")
	}
	if snapshot.RecordedAt.IsZero() {
		snapshot.RecordedAt = time.Now().UTC()
	}
	signals, err := json.Marshal(snapshot.Signals)
	if err != nil {
		return err
	}
	reasons, err := json.Marshal(snapshot.Assessment.Reasons)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO workload_snapshots(profile_id,tier,coordination_load,signals_json,reasons_json,recorded_at) VALUES(?,?,?,?,?,?)`, snapshot.ProfileID, snapshot.Assessment.Tier, snapshot.Assessment.CoordinationLoad, string(signals), string(reasons), formatTime(snapshot.RecordedAt))
	return err
}
