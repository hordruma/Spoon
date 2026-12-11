// SPDX-License-Identifier: Apache-2.0
package workload

import (
	"strings"
	"testing"
)

func TestAssessmentEscalatesCoordinationSupportWithoutReducingChallenge(t *testing.T) {
	a := Assess(Signals{ActiveProjects: 4, RunningAgents: 7, BlockedDecisions: 2, ContextSwitches: 8})
	if a.Tier != Protect || a.MaxActiveProjects != 1 || a.AllowNewStarts {
		t.Fatalf("unexpected assessment: %+v", a)
	}
	if !a.KeepChallengeLevel || !a.RequireHandoffPackets {
		t.Fatalf("support must preserve challenge and add handoffs: %+v", a)
	}
}

func TestAssessmentHonorsUserControls(t *testing.T) {
	a := Assess(Signals{ActiveProjects: 1, ForceProtect: true, MaxActiveOverride: 2})
	if a.Tier != Protect || a.MaxActiveProjects != 2 {
		t.Fatalf("unexpected overrides: %+v", a)
	}
}

func TestWorkingMemorySupportRaisesTransparentScaffolding(t *testing.T) {
	// High need (0.9) on attention and working memory raises scaffolding.
	a := Assess(Signals{ActiveProjects: 2, AttentionSupport: .9, WorkingMemorySupport: .9})
	if a.Tier != Anchor || !strings.Contains(strings.Join(a.Reasons, " "), "context memory support") {
		t.Fatalf("unexpected working-memory assessment: %+v", a)
	}
}

// Regression: a maximal-impairment reading (need 1.0) must trigger verification.
// The prior spared-ness `>0` guard gave the most-impaired user no support.
func TestMaxMonitoringNeedRequiresVerification(t *testing.T) {
	if !Assess(Signals{MonitoringSupport: 1.0}).RequireVerification {
		t.Fatal("need 1.0 must require verification")
	}
	if Assess(Signals{MonitoringSupport: 0}).RequireVerification {
		t.Fatal("need 0 must not require verification")
	}
}
