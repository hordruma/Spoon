// SPDX-License-Identifier: Apache-2.0
package orchestrator

import (
	"github.com/hordruma/spoon/internal/workload"
	"testing"
)

func TestPlanProtectsForegroundAndContinuesAutonomousWork(t *testing.T) {
	items := []WorkItem{
		{ID: "a", ProjectID: "alpha", Title: "Choose API", Priority: 10, NeedsUser: true},
		{ID: "b", ProjectID: "beta", Title: "Run tests", Priority: 9, Autonomous: true},
		{ID: "c", ProjectID: "gamma", Title: "Approve copy", Priority: 8, NeedsUser: true},
	}
	s := Plan(items, "alpha", workload.Assessment{MaxActiveProjects: 1})
	if len(s.Foreground) != 1 || s.Foreground[0].ID != "a" {
		t.Fatalf("foreground: %+v", s.Foreground)
	}
	if len(s.Autonomous) != 1 || s.Autonomous[0].ID != "b" {
		t.Fatalf("autonomous: %+v", s.Autonomous)
	}
	if len(s.Deferred) != 1 || len(s.Handoffs) != 1 {
		t.Fatalf("deferred: %+v", s)
	}
}

func TestPlanSurfacesBlockedItems(t *testing.T) {
	items := []WorkItem{
		{ID: "a", ProjectID: "alpha", Title: "Build", Priority: 10, Autonomous: true},
		// depends on a typo'd id that never completes → must be visible, not dropped.
		{ID: "b", ProjectID: "alpha", Title: "Deploy", Priority: 9, Autonomous: true, Dependencies: []string{"a2"}},
		// mutual cycle → both blocked, both visible.
		{ID: "c", ProjectID: "beta", Title: "C", Autonomous: true, Dependencies: []string{"d"}},
		{ID: "d", ProjectID: "beta", Title: "D", Autonomous: true, Dependencies: []string{"c"}},
	}
	s := Plan(items, "alpha", workload.Assessment{MaxActiveProjects: 3})
	blocked := map[string]bool{}
	for _, item := range s.Blocked {
		blocked[item.ID] = true
	}
	for _, id := range []string{"b", "c", "d"} {
		if !blocked[id] {
			t.Errorf("item %q should be in Blocked, got schedule %+v", id, s)
		}
	}
	if blocked["a"] {
		t.Errorf("ready item a must not be blocked")
	}
}
