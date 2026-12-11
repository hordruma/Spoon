// SPDX-License-Identifier: Apache-2.0

package router

import (
	"errors"
	"math/rand"
	"reflect"
	"testing"
)

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	r, err := New(testCandidates(), WithRand(rand.New(rand.NewSource(5))))
	if err != nil {
		t.Fatal(err)
	}
	// Drive some state in.
	for i := 0; i < 30; i++ {
		c := r.Select()
		if err := r.Record(c.ID, Outcome{Success: i%2 == 0, Usage: Usage{OutputTokens: 1000}}); err != nil {
			t.Fatal(err)
		}
	}
	snap := r.Snapshot()

	// Fresh router with identical candidates, restore, compare stats.
	r2, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Stats(), r2.Stats()) {
		t.Fatalf("stats differ after restore:\n%v\n%v", r.Stats(), r2.Stats())
	}
	// Total pulls preserved: Snapshot again should equal the first.
	if !reflect.DeepEqual(r2.Snapshot(), snap) {
		t.Fatalf("re-snapshot differs:\n%+v\n%+v", r2.Snapshot(), snap)
	}
}

func TestRestoreUnknownIDFailsLoud(t *testing.T) {
	r, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	bad := Snapshot{Arms: []ArmState{{ID: "ghost", Pulls: 3, Mean: 0.5}}}
	if err := r.Restore(bad); !errors.Is(err, ErrUnknownID) {
		t.Fatalf("Restore err = %v, want ErrUnknownID", err)
	}
	// Router must be untouched by a rejected restore.
	for _, s := range r.Stats() {
		if s.Pulls != 0 {
			t.Fatalf("router mutated by failed restore: %+v", s)
		}
	}
}

func TestRestoreZeroesMissingArms(t *testing.T) {
	r, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	// Give arm "a" some state, then restore a snapshot that only mentions "b".
	if err := r.Record("a", Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{Arms: []ArmState{{ID: "b", Pulls: 2, Mean: 0.4}}}
	if err := r.Restore(snap); err != nil {
		t.Fatal(err)
	}
	stats := statByID(r.Stats())
	if stats["a"].Pulls != 0 {
		t.Fatalf("arm a not zeroed on restore: %+v", stats["a"])
	}
	if stats["b"].Pulls != 2 || stats["b"].MeanReward != 0.4 {
		t.Fatalf("arm b not restored: %+v", stats["b"])
	}
}

// fakeStore exercises the Store seam shape.
type fakeStore struct {
	snap *Snapshot
}

func (f *fakeStore) Load() (*Snapshot, error) { return f.snap, nil }
func (f *fakeStore) Save(s *Snapshot) error   { f.snap = s; return nil }

func TestStoreSeamUsage(t *testing.T) {
	var store Store = &fakeStore{}
	r, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Record("b", Outcome{Success: true}); err != nil {
		t.Fatal(err)
	}
	s := r.Snapshot()
	if err := store.Save(&s); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	r2, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Restore(*loaded); err != nil {
		t.Fatal(err)
	}
	if r2.Stats()[1].Pulls != 1 {
		t.Fatalf("store round-trip lost state: %+v", r2.Stats())
	}
}
