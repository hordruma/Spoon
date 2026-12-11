// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

func TestProfileAssessmentRepositories(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "profiles.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.PutProfile(ctx, Profile{ID: "p1", Name: "Reference", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	p, err := s.Profile(ctx, "p1")
	if err != nil || p.Name != "Reference" {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
	a := Assessment{ID: "a1", ProfileID: "p1", Instrument: "BRIEF-A", Source: "clinical_report", AssessedAt: now}
	r := StoredReading{ID: "r1", Reading: scoring.Reading{Dimension: "working_memory", Axis: scoring.Deployment, Provenance: scoring.Clinical, Value: .12, RecordedAt: now}}
	if err := s.AddAssessment(ctx, a, []StoredReading{r}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Readings(ctx, "p1", "working_memory")
	if err != nil || len(got) != 1 || got[0].Value != .12 {
		t.Fatalf("readings=%+v err=%v", got, err)
	}
}

func TestAssessmentInsertIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(ctx, filepath.Join(t.TempDir(), "x.db"), &memoryKeys{values: map[string]string{}})
	defer s.Close()
	_ = s.PutProfile(ctx, Profile{ID: "p", Name: "P"})
	a := Assessment{ID: "a", ProfileID: "p", Instrument: "generic"}
	err := s.AddAssessment(ctx, a, []StoredReading{{ID: "", Reading: scoring.Reading{Dimension: "x"}}})
	if err == nil {
		t.Fatal("expected error")
	}
	var count int
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM assessments WHERE id='a'`).Scan(&count)
	if count != 0 {
		t.Fatalf("assessment committed despite reading failure")
	}
}

func TestProfileNotFound(t *testing.T) {
	s, _ := Open(context.Background(), filepath.Join(t.TempDir(), "x.db"), &memoryKeys{values: map[string]string{}})
	defer s.Close()
	_, err := s.Profile(context.Background(), "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
}
