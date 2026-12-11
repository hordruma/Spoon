// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// EventRecord is an append-only, source-attributed fact received from a coding
// engine. Structured fields that vary by connector live in Data; callers must
// not infer success from the event name alone.
type EventRecord struct {
	ID         int64          `json:"id"`
	ProfileID  string         `json:"profileId"`
	TaskID     string         `json:"taskId"`
	Type       string         `json:"type"`
	Source     string         `json:"source"`
	OccurredAt time.Time      `json:"occurredAt"`
	Data       map[string]any `json:"data"`
}

func (s *Store) AppendEvent(ctx context.Context, event EventRecord) (int64, error) {
	if event.Type == "" || event.Source == "" {
		return 0, fmt.Errorf("event type and source are required")
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	if event.Data == nil {
		event.Data = map[string]any{}
	}
	raw, err := json.Marshal(event.Data)
	if err != nil {
		return 0, fmt.Errorf("encode event data: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO events(profile_id,task_id,type,source,occurred_at,data_json) VALUES(?,?,?,?,?,?)`, event.ProfileID, event.TaskID, event.Type, event.Source, formatTime(event.OccurredAt), string(raw))
	if err != nil {
		return 0, fmt.Errorf("append event: %w", err)
	}
	return result.LastInsertId()
}

func (s *Store) Events(ctx context.Context, limit int) ([]EventRecord, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,COALESCE(profile_id,''),COALESCE(task_id,''),type,source,occurred_at,data_json FROM events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	out := make([]EventRecord, 0)
	for rows.Next() {
		var event EventRecord
		var occurred, raw string
		if err := rows.Scan(&event.ID, &event.ProfileID, &event.TaskID, &event.Type, &event.Source, &occurred, &raw); err != nil {
			return nil, err
		}
		event.OccurredAt, err = parseTime(occurred)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &event.Data); err != nil {
			return nil, fmt.Errorf("decode event %d: %w", event.ID, err)
		}
		out = append(out, event)
	}
	return out, rows.Err()
}
