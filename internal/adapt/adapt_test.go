// SPDX-License-Identifier: Apache-2.0

package adapt

import (
	"context"
	"testing"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/profile/scoring"
)

func dep(dim string, value float64) scoring.Reading {
	return scoring.Reading{Dimension: dim, Axis: scoring.Deployment, Provenance: scoring.Clinical, Value: value}
}

func TestFromReadingsPolarityAndPresence(t *testing.T) {
	readings := []scoring.Reading{
		dep("task_monitoring", 0.0), // maximal impairment
		dep("working_memory", 0.9),  // spared
		dep("initiation", 0.1),      // impaired
		// attention has no reading at all
	}
	s := FromReadings(readings)
	if s.TaskMonitoring != 1.0 {
		t.Errorf("max-impairment 0.0 must yield need 1.0, got %.2f", s.TaskMonitoring)
	}
	if s.WorkingMemory > 0.11 {
		t.Errorf("spared 0.9 must yield low need, got %.2f", s.WorkingMemory)
	}
	if s.Initiation < 0.89 {
		t.Errorf("impaired 0.1 must yield high need, got %.2f", s.Initiation)
	}
	if s.Attention != 0 {
		t.Errorf("absent dimension must yield 0 need, got %.2f", s.Attention)
	}
}

func TestAdaptersActivation(t *testing.T) {
	// High monitoring + WM + initiation need, spared impulse control.
	s := Support{TaskMonitoring: 1.0, WorkingMemory: 0.8, Initiation: 0.7, Impulsivity: 0.2}
	names := map[string]bool{}
	for _, a := range s.Adapters() {
		names[a.Name()] = true
	}
	for _, want := range []string{"verification", "re-anchor", "initiation"} {
		if !names[want] {
			t.Errorf("expected %q active", want)
		}
	}
	if names["impulsivity-guard"] {
		t.Errorf("impulsivity should be inactive at need 0.2")
	}
	if got := len(Support{}.Adapters()); got != 0 {
		t.Errorf("spared profile must activate no adapters, got %d", got)
	}
}

func TestVerificationInjectsOnce(t *testing.T) {
	a := &verificationAdapter{need: 1.0}
	d, _ := a.BeforeStep(context.Background(), &engine.StepContext{})
	if d == nil || d.Kind != engine.DirectiveInject {
		t.Fatalf("first pre-provider step should inject, got %+v", d)
	}
	if d2, _ := a.BeforeStep(context.Background(), &engine.StepContext{}); d2 != nil {
		t.Fatalf("verification must inject only once, got %+v", d2)
	}
	// Never fires on a pending tool call.
	fresh := &verificationAdapter{need: 1.0}
	if d3, _ := fresh.BeforeStep(context.Background(), &engine.StepContext{PendingToolCall: &engine.ToolCall{Name: "git"}}); d3 != nil {
		t.Fatalf("verification must not fire on a pending tool call, got %+v", d3)
	}
}

func TestImpulsivityCooldownOnlyOnDestructive(t *testing.T) {
	a := &impulsivityAdapter{need: 1.0}
	call := &engine.ToolCall{Name: "git"}
	if d, _ := a.BeforeStep(context.Background(), &engine.StepContext{PendingToolCall: call, PendingRisk: engine.RiskMedium}); d != nil {
		t.Fatalf("must not gate a medium-risk action, got %+v", d)
	}
	d, _ := a.BeforeStep(context.Background(), &engine.StepContext{PendingToolCall: call, PendingRisk: engine.RiskDestructive})
	if d == nil || d.Kind != engine.DirectiveCooldown || d.Cooldown <= 0 {
		t.Fatalf("destructive action must get a cooldown, got %+v", d)
	}
}

func TestReAnchorIsDriftTriggered(t *testing.T) {
	a := &reAnchorAdapter{need: 1.0}
	// No re-anchor before the interval elapses.
	if d, _ := a.BeforeStep(context.Background(), &engine.StepContext{}); d != nil {
		t.Fatalf("should not re-anchor immediately, got %+v", d)
	}
	// An error makes the very next pre-provider step re-anchor.
	_ = a.AfterStep(context.Background(), &engine.StepResult{ToolResult: &engine.ToolResult{IsError: true}})
	d, _ := a.BeforeStep(context.Background(), &engine.StepContext{})
	if d == nil || d.Kind != engine.DirectiveInject {
		t.Fatalf("error should trigger a re-anchor, got %+v", d)
	}
	// After the interval elapses, a routine re-anchor fires.
	for i := 0; i < reAnchorEvery; i++ {
		_ = a.AfterStep(context.Background(), &engine.StepResult{})
	}
	if d2, _ := a.BeforeStep(context.Background(), &engine.StepContext{}); d2 == nil {
		t.Fatalf("routine re-anchor should fire after %d steps", reAnchorEvery)
	}
}

func TestSummaryListsActiveAdapters(t *testing.T) {
	s := Support{TaskMonitoring: 1.0}
	sum := s.Summary()
	if len(sum) != 1 || sum[0].Adapter != "verification" || sum[0].Need != 1.0 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}
