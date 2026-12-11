// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"fmt"
	"time"
)

// Intervention kinds.
const (
	InterventionKind = "intervention" // an adapter shaped a step
	OutcomeKind      = "outcome"      // a step resolved (ok / error / declined / aborted)
)

// Intervention is one adaptation-telemetry record for a run: either an adapter
// intervention (Kind=InterventionKind, Label=adapter name) or a step outcome
// (Kind=OutcomeKind, Label=outcome name). It feeds the "is this helping?"
// aggregation. Records are append-only and never carry tool inputs/outputs or
// model content — only labels — so no secret can leak through this path.
type Intervention struct {
	ID         int64     `json:"id"`
	ProfileID  string    `json:"profileId"`
	SessionID  string    `json:"sessionId"`
	Kind       string    `json:"kind"`
	Label      string    `json:"label"`
	Detail     string    `json:"detail"`
	OccurredAt time.Time `json:"occurredAt"`
}

// AddIntervention appends one telemetry record.
func (s *Store) AddIntervention(ctx context.Context, in Intervention) (int64, error) {
	if in.ProfileID == "" || in.SessionID == "" || in.Kind == "" || in.Label == "" {
		return 0, fmt.Errorf("intervention profile, session, kind, and label are required")
	}
	if in.OccurredAt.IsZero() {
		in.OccurredAt = time.Now().UTC()
	}
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO interventions(profile_id,session_id,kind,label,detail,occurred_at) VALUES(?,?,?,?,?,?)`,
		in.ProfileID, in.SessionID, in.Kind, in.Label, in.Detail, formatTime(in.OccurredAt))
	if err != nil {
		return 0, fmt.Errorf("add intervention: %w", err)
	}
	return result.LastInsertId()
}

// Interventions returns the most recent telemetry records for a profile, newest
// first, capped at limit (default 500, max 5000).
func (s *Store) Interventions(ctx context.Context, profileID string, limit int) ([]Intervention, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,profile_id,session_id,kind,label,detail,occurred_at FROM interventions WHERE profile_id=? ORDER BY id DESC LIMIT ?`,
		profileID, limit)
	if err != nil {
		return nil, fmt.Errorf("list interventions: %w", err)
	}
	defer rows.Close()
	out := make([]Intervention, 0)
	for rows.Next() {
		var in Intervention
		var occurred string
		if err := rows.Scan(&in.ID, &in.ProfileID, &in.SessionID, &in.Kind, &in.Label, &in.Detail, &occurred); err != nil {
			return nil, err
		}
		t, err := parseTime(occurred)
		if err != nil {
			return nil, fmt.Errorf("parse intervention time: %w", err)
		}
		in.OccurredAt = t
		out = append(out, in)
	}
	return out, rows.Err()
}
