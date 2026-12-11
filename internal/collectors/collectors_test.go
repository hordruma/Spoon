// SPDX-License-Identifier: Apache-2.0

package collectors

import (
	"math"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func ev(project string, exit int, offset int) store.EventRecord {
	return store.EventRecord{
		OccurredAt: time.Unix(int64(offset), 0),
		Data:       map[string]any{"projectId": project, "exitCode": exit},
	}
}

func readingFor(rs []scoring.Reading, dim string) (scoring.Reading, bool) {
	for _, r := range rs {
		if r.Dimension == dim {
			return r, true
		}
	}
	return scoring.Reading{}, false
}

func TestTaskMonitoringFromErrorRate(t *testing.T) {
	var events []store.EventRecord
	// 20 commands, 5 failed → error rate 0.25 → spared 0.75.
	for i := 0; i < 20; i++ {
		code := 0
		if i < 5 {
			code = 1
		}
		events = append(events, ev("p", code, i))
	}
	rs := PassiveReadings(events, nil, time.Unix(1000, 0))
	r, ok := readingFor(rs, "task_monitoring")
	if !ok {
		t.Fatal("expected a task_monitoring reading")
	}
	if r.Axis != scoring.Deployment || r.Provenance != scoring.Passive {
		t.Fatalf("wrong axis/provenance: %+v", r)
	}
	if math.Abs(r.Value-0.75) > 0.001 {
		t.Fatalf("spared = %.3f, want 0.75", r.Value)
	}
}

func TestBelowMinSamplesEmitsNothing(t *testing.T) {
	var events []store.EventRecord
	for i := 0; i < 3; i++ {
		events = append(events, ev("p", 0, i))
	}
	if rs := PassiveReadings(events, nil, time.Unix(1, 0)); len(rs) != 0 {
		t.Fatalf("thin log must emit no readings, got %+v", rs)
	}
}

func TestAttentionFromSwitches(t *testing.T) {
	// 11 events alternating between two projects → 10 switches / 10 transitions = 1.0 → spared 0.
	var events []store.EventRecord
	for i := 0; i < 11; i++ {
		p := "a"
		if i%2 == 1 {
			p = "b"
		}
		events = append(events, ev(p, 0, i))
	}
	rs := PassiveReadings(events, nil, time.Unix(1, 0))
	r, ok := readingFor(rs, "attention")
	if !ok {
		t.Fatal("expected an attention reading")
	}
	if r.Value > 0.001 {
		t.Fatalf("constant switching should score near 0 spared, got %.3f", r.Value)
	}
}

func TestImpulsivityFromOverrides(t *testing.T) {
	// 3 overrides (cooldown→approved), 3 honored (cooldown→declined) across sessions.
	var iv []store.Intervention
	id := int64(0)
	add := func(session, kind, label string) {
		id++
		iv = append(iv, store.Intervention{ID: id, SessionID: session, Kind: kind, Label: label})
	}
	for i := 0; i < 3; i++ {
		s := "ovr" + string(rune('a'+i))
		add(s, store.InterventionKind, "impulsivity-guard")
		add(s, store.OutcomeKind, "approved")
	}
	for i := 0; i < 3; i++ {
		s := "hon" + string(rune('a'+i))
		add(s, store.InterventionKind, "impulsivity-guard")
		add(s, store.OutcomeKind, "declined")
	}
	rs := PassiveReadings(nil, iv, time.Unix(1, 0))
	r, ok := readingFor(rs, "inhibition")
	if !ok {
		t.Fatal("expected an inhibition reading")
	}
	// 3 overrides / 6 pairs = 0.5 override rate → spared 0.5.
	if math.Abs(r.Value-0.5) > 0.001 {
		t.Fatalf("spared = %.3f, want 0.5", r.Value)
	}
}

func TestExitCodeShapes(t *testing.T) {
	cases := []any{0, int64(0), float64(0), "0"}
	for _, c := range cases {
		if code, ok := exitCode(map[string]any{"exitCode": c}); !ok || code != 0 {
			t.Errorf("exitCode(%v) = %d,%v", c, code, ok)
		}
	}
	if _, ok := exitCode(map[string]any{}); ok {
		t.Error("missing exitCode must report ok=false")
	}
}
