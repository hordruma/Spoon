// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func TestBuildStatsSplitsAxesAndDissociation(t *testing.T) {
	readings := []scoring.Reading{
		{Dimension: "working_memory", Axis: scoring.Capacity, Provenance: scoring.Clinical, Value: 0.90},
		{Dimension: "processing_speed", Axis: scoring.Capacity, Provenance: scoring.Clinical, Value: 0.80},
		{Dimension: "task_monitoring", Axis: scoring.Deployment, Provenance: scoring.Clinical, Value: 0.00},
		{Dimension: "working_memory", Axis: scoring.Deployment, Provenance: scoring.Clinical, Value: 0.00},
	}
	v := buildStats(readings)
	if len(v.Capacity) != 2 || len(v.Deployment) != 2 {
		t.Fatalf("axis split wrong: cap=%d dep=%d", len(v.Capacity), len(v.Deployment))
	}
	if math.Abs(v.MeanCapacity-0.85) > 0.001 || v.MeanDeployment != 0 {
		t.Fatalf("means wrong: cap=%.3f dep=%.3f", v.MeanCapacity, v.MeanDeployment)
	}
	if math.Abs(v.Dissociation-0.85) > 0.001 {
		t.Fatalf("dissociation = %.3f, want 0.85", v.Dissociation)
	}
	// Maximal deployment impairment must surface verification + re-anchor.
	names := map[string]bool{}
	for _, a := range v.Adapters {
		names[a.Adapter] = true
	}
	if !names["verification"] || !names["re-anchor"] {
		t.Fatalf("expected verification and re-anchor active, got %+v", v.Adapters)
	}
}

func TestAggregateActivity(t *testing.T) {
	items := []store.Intervention{
		{SessionID: "s1", Kind: store.InterventionKind, Label: "verification"},
		{SessionID: "s1", Kind: store.InterventionKind, Label: "verification"},
		{SessionID: "s1", Kind: store.OutcomeKind, Label: "tool_error"},
		{SessionID: "s2", Kind: store.InterventionKind, Label: "re-anchor"},
		{SessionID: "s2", Kind: store.OutcomeKind, Label: "completed"},
	}
	a := aggregateActivity(items)
	if a.Sessions != 2 {
		t.Errorf("sessions = %d, want 2", a.Sessions)
	}
	if a.Interventions["verification"] != 2 || a.Interventions["re-anchor"] != 1 {
		t.Errorf("intervention counts wrong: %+v", a.Interventions)
	}
	if a.Outcomes["tool_error"] != 1 || a.Outcomes["completed"] != 1 {
		t.Errorf("outcome counts wrong: %+v", a.Outcomes)
	}
}

func TestAggregateActivityCooldownTension(t *testing.T) {
	// s1: cooldown then approved = override. s2: cooldown then declined = honored.
	items := []store.Intervention{
		{ID: 1, SessionID: "s1", Kind: store.InterventionKind, Label: "impulsivity-guard", Detail: "cooldown"},
		{ID: 2, SessionID: "s1", Kind: store.OutcomeKind, Label: "approved"},
		{ID: 3, SessionID: "s2", Kind: store.InterventionKind, Label: "impulsivity-guard", Detail: "cooldown"},
		{ID: 4, SessionID: "s2", Kind: store.OutcomeKind, Label: "declined"},
	}
	a := aggregateActivity(items)
	if a.Overrides != 1 || a.Honored != 1 {
		t.Fatalf("tension pairing wrong: overrides=%d honored=%d", a.Overrides, a.Honored)
	}
}

func TestStatsCommandRuns(t *testing.T) {
	old := profileKeyStore
	profileKeyStore = &cliMemoryKeys{values: map[string]string{}}
	t.Cleanup(func() { profileKeyStore = old })

	dir := t.TempDir()
	db := filepath.Join(dir, "profile.db")
	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(dir, "wais.json")
	if err := os.WriteFile(report, []byte(`{"instrument":"WAIS-IV Digit Span","scores":{"digit_span_percentile":85}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	imp := newProfileImportCmd(&db)
	imp.SetArgs([]string{report, "--profile", "reference", "--assessment", "w1"})
	if err := imp.Execute(); err != nil {
		t.Fatal(err)
	}
	stats := newStatsCmd()
	var out bytes.Buffer
	stats.SetOut(&out)
	stats.SetArgs([]string{"reference", "--db", db})
	if err := stats.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CAPACITY") || !strings.Contains(out.String(), "working_memory") {
		t.Fatalf("stats output unexpected:\n%s", out.String())
	}
}
