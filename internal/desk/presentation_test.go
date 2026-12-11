// SPDX-License-Identifier: Apache-2.0
package desk

import (
	"strings"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/workload"
	"testing"
)

func TestPresentationAdaptsWithoutTypeLabels(t *testing.T) {
	rs := []store.StoredReading{{Reading: scoring.Reading{Dimension: "attention", Axis: scoring.Deployment, Value: .2}}, {Reading: scoring.Reading{Dimension: "task_monitoring", Axis: scoring.Deployment, Value: .2}}}
	p := presentation(rs, "")
	if p.Mode != "verify" || p.SingleLane || !p.EmphasizeVerification || p.Density != "quiet" {
		t.Fatalf("p=%+v", p)
	}
	p = presentation(rs, "overview")
	if p.Mode != "overview" || p.SingleLane {
		t.Fatalf("override=%+v", p)
	}
}

func TestWorkingMemoryKeepsContextVisibleAndAdaptiveProtectNarrowsThePortfolio(t *testing.T) {
	rs := []store.StoredReading{{Reading: scoring.Reading{Dimension: "working_memory", Axis: scoring.Deployment, Value: .25}}}
	p := AdaptivePresentationWithPreferences(rs, "adaptive", workload.Observe, PresentationPreferences{})
	if p.Mode != "anchor" || !p.PersistentAnchor || p.Density != "quiet" || !strings.Contains(p.Reason, "Context") {
		t.Fatalf("working-memory presentation=%+v", p)
	}
	p = AdaptivePresentationWithPreferences(rs, "adaptive", workload.Protect, PresentationPreferences{})
	if p.Mode != "focus" || !p.SingleLane || !p.PersistentAnchor || !strings.Contains(p.Reason, "protected focus") {
		t.Fatalf("protected presentation=%+v", p)
	}
}

func TestExplicitSplitWorkspaceSurvivesProtectTier(t *testing.T) {
	rs := []store.StoredReading{{Reading: scoring.Reading{Dimension: "attention", Axis: scoring.Deployment, Value: .25}}}
	p := AdaptivePresentationWithPreferences(rs, "adaptive", workload.Protect, PresentationPreferences{WorkspaceMode: "split", VisibleLanes: 2})
	if p.Mode != "split" || p.VisibleLanes != 2 || p.SingleLane || !p.PersistentAnchor || !strings.Contains(p.Reason, "your split workspace") {
		t.Fatalf("split presentation=%+v", p)
	}
}
