// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

var ErrNotFound = errors.New("profile store: not found")

type Profile struct {
	ID        string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Assessment struct {
	ID         string
	ProfileID  string
	Instrument string
	Source     string
	AssessedAt time.Time
	ImportedAt time.Time
	Notes      string
}

type StoredReading struct {
	ID           string
	ProfileID    string
	AssessmentID string
	scoring.Reading
}

func (s *Store) PutProfile(ctx context.Context, p Profile) error {
	if p.ID == "" || p.Name == "" {
		return errors.New("profile id and name are required")
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO profiles(id,name,created_at,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, updated_at=excluded.updated_at`, p.ID, p.Name, formatTime(p.CreatedAt), formatTime(p.UpdatedAt))
	if err != nil {
		return fmt.Errorf("store: put profile: %w", err)
	}
	return nil
}

func (s *Store) Profile(ctx context.Context, id string) (Profile, error) {
	var p Profile
	var created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT id,name,created_at,updated_at FROM profiles WHERE id=?`, id).Scan(&p.ID, &p.Name, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, fmt.Errorf("store: get profile: %w", err)
	}
	p.CreatedAt, err = parseTime(created)
	if err != nil {
		return Profile{}, err
	}
	p.UpdatedAt, err = parseTime(updated)
	if err != nil {
		return Profile{}, err
	}
	return p, nil
}

// AddAssessment atomically persists an assessment and all mapped readings.
func (s *Store) AddAssessment(ctx context.Context, a Assessment, readings []StoredReading) error {
	if a.ID == "" || a.ProfileID == "" || a.Instrument == "" {
		return errors.New("assessment id, profile id, and instrument are required")
	}
	if a.ImportedAt.IsZero() {
		a.ImportedAt = time.Now().UTC()
	}
	if a.AssessedAt.IsZero() {
		a.AssessedAt = a.ImportedAt
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin assessment: %w", err)
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO assessments(id,profile_id,instrument,source,assessed_at,imported_at,notes) VALUES(?,?,?,?,?,?,?)`,
		a.ID, a.ProfileID, a.Instrument, a.Source, formatTime(a.AssessedAt), formatTime(a.ImportedAt), a.Notes)
	if err != nil {
		return fmt.Errorf("store: add assessment: %w", err)
	}
	for _, r := range readings {
		if r.ID == "" || r.Dimension == "" {
			return errors.New("reading id and dimension are required")
		}
		recorded := r.RecordedAt
		if recorded.IsZero() {
			recorded = a.AssessedAt
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO dimension_readings(id,profile_id,assessment_id,dimension,axis,provenance,value,recorded_at) VALUES(?,?,?,?,?,?,?,?)`,
			r.ID, a.ProfileID, a.ID, r.Dimension, string(r.Axis), string(r.Provenance), r.Value, formatTime(recorded))
		if err != nil {
			return fmt.Errorf("store: add reading %s: %w", r.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit assessment: %w", err)
	}
	return nil
}

func (s *Store) Readings(ctx context.Context, profileID, dimension string) ([]StoredReading, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,profile_id,COALESCE(assessment_id,''),dimension,axis,provenance,value,recorded_at
		FROM dimension_readings WHERE profile_id=? AND (?='' OR dimension=?) ORDER BY recorded_at`, profileID, dimension, dimension)
	if err != nil {
		return nil, fmt.Errorf("store: list readings: %w", err)
	}
	defer rows.Close()
	var out []StoredReading
	for rows.Next() {
		var r StoredReading
		var axis, provenance, recorded string
		if err := rows.Scan(&r.ID, &r.ProfileID, &r.AssessmentID, &r.Dimension, &axis, &provenance, &r.Value, &recorded); err != nil {
			return nil, err
		}
		r.Axis, r.Provenance = scoring.Axis(axis), scoring.Provenance(provenance)
		r.RecordedAt, err = parseTime(recorded)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func parseTime(value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: invalid timestamp %q: %w", value, err)
	}
	return t, nil
}
