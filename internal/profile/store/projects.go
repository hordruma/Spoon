// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type Project struct {
	ID, Name, Path, Status string
	Pinned                 bool
	CreatedAt, UpdatedAt   time.Time
}
type SwarmRun struct {
	ID, ProjectID, Goal, Status, Provider string
	StartedAt, UpdatedAt                  time.Time
	Agents                                []SwarmAgent
}
type SwarmAgent struct {
	ID, RunID, Name, Role, Status, Summary string
	UpdatedAt                              time.Time
}

func (s *Store) PutProject(ctx context.Context, p Project) error {
	if p.ID == "" || p.Name == "" || p.Path == "" {
		return fmt.Errorf("project id, name, and path are required")
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	if p.Status == "" {
		p.Status = "idle"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO projects(id,name,path,status,pinned,created_at,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,path=excluded.path,status=excluded.status,pinned=excluded.pinned,updated_at=excluded.updated_at`, p.ID, p.Name, p.Path, p.Status, p.Pinned, formatTime(p.CreatedAt), formatTime(p.UpdatedAt))
	return err
}
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,path,status,pinned,created_at,updated_at FROM projects ORDER BY pinned DESC,updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		var c, u string
		if err := rows.Scan(&p.ID, &p.Name, &p.Path, &p.Status, &p.Pinned, &c, &u); err != nil {
			return nil, err
		}
		p.CreatedAt, _ = parseTime(c)
		p.UpdatedAt, _ = parseTime(u)
		out = append(out, p)
	}
	return out, rows.Err()
}
func (s *Store) PutSwarm(ctx context.Context, r SwarmRun) error {
	if r.ID == "" || r.ProjectID == "" || r.Goal == "" {
		return fmt.Errorf("swarm id, project id, and goal are required")
	}
	now := time.Now().UTC()
	if r.StartedAt.IsZero() {
		r.StartedAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}
	if r.Status == "" {
		r.Status = "running"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO swarm_runs(id,project_id,goal,status,provider,started_at,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET goal=excluded.goal,status=excluded.status,provider=excluded.provider,updated_at=excluded.updated_at`, r.ID, r.ProjectID, r.Goal, r.Status, r.Provider, formatTime(r.StartedAt), formatTime(r.UpdatedAt)); err != nil {
		return err
	}
	for _, a := range r.Agents {
		if a.ID == "" {
			return fmt.Errorf("agent id is required")
		}
		if a.UpdatedAt.IsZero() {
			a.UpdatedAt = now
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO swarm_agents(id,run_id,name,role,status,summary,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,role=excluded.role,status=excluded.status,summary=excluded.summary,updated_at=excluded.updated_at`, a.ID, r.ID, a.Name, a.Role, a.Status, a.Summary, formatTime(a.UpdatedAt))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Swarm returns one run by id (without its agents); ok is false when absent.
func (s *Store) Swarm(ctx context.Context, id string) (r SwarmRun, ok bool, err error) {
	var st, up string
	err = s.db.QueryRowContext(ctx, `SELECT id,project_id,goal,status,provider,started_at,updated_at FROM swarm_runs WHERE id=?`, id).Scan(&r.ID, &r.ProjectID, &r.Goal, &r.Status, &r.Provider, &st, &up)
	if err == sql.ErrNoRows {
		return SwarmRun{}, false, nil
	}
	if err != nil {
		return SwarmRun{}, false, err
	}
	r.StartedAt, _ = parseTime(st)
	r.UpdatedAt, _ = parseTime(up)
	return r, true, nil
}

func (s *Store) Swarms(ctx context.Context) ([]SwarmRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,goal,status,provider,started_at,updated_at FROM swarm_runs ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SwarmRun
	for rows.Next() {
		var r SwarmRun
		var st, up string
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Goal, &r.Status, &r.Provider, &st, &up); err != nil {
			return nil, err
		}
		r.StartedAt, _ = parseTime(st)
		r.UpdatedAt, _ = parseTime(up)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		agents, err := s.agents(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Agents = agents
	}
	return out, nil
}
func (s *Store) agents(ctx context.Context, runID string) ([]SwarmAgent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,run_id,name,role,status,summary,updated_at FROM swarm_agents WHERE run_id=? ORDER BY updated_at`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SwarmAgent
	for rows.Next() {
		var a SwarmAgent
		var u string
		if err := rows.Scan(&a.ID, &a.RunID, &a.Name, &a.Role, &a.Status, &a.Summary, &u); err != nil {
			return nil, err
		}
		a.UpdatedAt, _ = parseTime(u)
		out = append(out, a)
	}
	return out, rows.Err()
}
