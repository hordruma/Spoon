// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"fmt"
	"time"
)

// BatterySample is one raw metric from a battery run (e.g. median_rt_ms for a
// reaction-time task, max_span for a digit-span task). Accumulated samples are
// the substrate for data-derived capacity norms (M6).
type BatterySample struct {
	ID         int64     `json:"id"`
	ProfileID  string    `json:"profileId"`
	TaskID     string    `json:"taskId"`
	Metric     string    `json:"metric"`
	Value      float64   `json:"value"`
	RecordedAt time.Time `json:"recordedAt"`
}

// AddBatterySample appends one raw metric sample.
func (s *Store) AddBatterySample(ctx context.Context, sample BatterySample) error {
	if sample.ProfileID == "" || sample.TaskID == "" || sample.Metric == "" {
		return fmt.Errorf("battery sample profile, task, and metric are required")
	}
	if sample.RecordedAt.IsZero() {
		sample.RecordedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO battery_samples(profile_id,task_id,metric,value,recorded_at) VALUES(?,?,?,?,?)`,
		sample.ProfileID, sample.TaskID, sample.Metric, sample.Value, formatTime(sample.RecordedAt))
	if err != nil {
		return fmt.Errorf("add battery sample: %w", err)
	}
	return nil
}

// BatterySamples returns the recorded values for one (task, metric) on a profile,
// oldest first. A blank metric returns every metric for the task.
func (s *Store) BatterySamples(ctx context.Context, profileID, taskID, metric string) ([]BatterySample, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,profile_id,task_id,metric,value,recorded_at FROM battery_samples
		 WHERE profile_id=? AND task_id=? AND (?='' OR metric=?) ORDER BY id ASC`,
		profileID, taskID, metric, metric)
	if err != nil {
		return nil, fmt.Errorf("list battery samples: %w", err)
	}
	defer rows.Close()
	out := make([]BatterySample, 0)
	for rows.Next() {
		var b BatterySample
		var recorded string
		if err := rows.Scan(&b.ID, &b.ProfileID, &b.TaskID, &b.Metric, &b.Value, &recorded); err != nil {
			return nil, err
		}
		t, err := parseTime(recorded)
		if err != nil {
			return nil, fmt.Errorf("parse battery sample time: %w", err)
		}
		b.RecordedAt = t
		out = append(out, b)
	}
	return out, rows.Err()
}
