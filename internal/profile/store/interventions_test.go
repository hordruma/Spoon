// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openInterventionStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "iv.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestInterventionsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openInterventionStore(t)
	rows := []Intervention{
		{ProfileID: "reference", SessionID: "s1", Kind: InterventionKind, Label: "verification", Detail: "inject", OccurredAt: time.Unix(10, 0)},
		{ProfileID: "reference", SessionID: "s1", Kind: OutcomeKind, Label: "tool_error", Detail: "shell", OccurredAt: time.Unix(11, 0)},
		{ProfileID: "other", SessionID: "s2", Kind: OutcomeKind, Label: "completed", OccurredAt: time.Unix(12, 0)},
	}
	for _, r := range rows {
		if _, err := s.AddIntervention(ctx, r); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	got, err := s.Interventions(ctx, "reference", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 rows for reference, got %d", len(got))
	}
	// Newest first.
	if got[0].Label != "tool_error" || got[1].Label != "verification" {
		t.Fatalf("unexpected order: %+v", got)
	}
	if got[1].Detail != "inject" || got[1].Kind != InterventionKind {
		t.Fatalf("round-trip lost fields: %+v", got[1])
	}
}

func TestAddInterventionValidates(t *testing.T) {
	s := openInterventionStore(t)
	if _, err := s.AddIntervention(context.Background(), Intervention{ProfileID: "p"}); err == nil {
		t.Fatal("expected validation error for incomplete record")
	}
}
