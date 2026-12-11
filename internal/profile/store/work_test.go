// SPDX-License-Identifier: Apache-2.0
package store

import (
	"context"
	"github.com/hordruma/spoon/internal/orchestrator"
	"path/filepath"
	"testing"
)

func TestWorkItemsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "work.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProject(ctx, Project{ID: "p", Name: "Project", Path: filepath.Join(t.TempDir(), "p")}); err != nil {
		t.Fatal(err)
	}
	want := orchestrator.WorkItem{ID: "w", ProjectID: "p", Title: "Review decision", Priority: 4, NeedsUser: true, Dependencies: []string{"done"}}
	if err := s.PutWorkItem(ctx, want); err != nil {
		t.Fatal(err)
	}
	items, err := s.WorkItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Title != want.Title || len(items[0].Dependencies) != 1 {
		t.Fatalf("items: %+v", items)
	}
	if err := s.ApplyWorkItemAction(ctx, "w", "send_background"); err != nil {
		t.Fatal(err)
	}
	items, err = s.WorkItems(ctx)
	if err != nil || items[0].Status != "running" || !items[0].Autonomous || items[0].NeedsUser {
		t.Fatalf("background item=%+v err=%v", items[0], err)
	}
	if err := s.ApplyWorkItemAction(ctx, "w", "bring_forward"); err != nil {
		t.Fatal(err)
	}
	items, _ = s.WorkItems(ctx)
	if items[0].Status != "queued" || !items[0].NeedsUser || items[0].Autonomous {
		t.Fatalf("foreground item=%+v", items[0])
	}
}

func TestWorkItemActionFailsLoud(t *testing.T) {
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "actions.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.ApplyWorkItemAction(context.Background(), "missing", "complete"); err == nil {
		t.Fatal("expected missing work item error")
	}
	if err := s.ApplyWorkItemAction(context.Background(), "missing", "guess"); err == nil {
		t.Fatal("expected unsupported action error")
	}
}
