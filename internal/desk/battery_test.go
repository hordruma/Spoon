// SPDX-License-Identifier: Apache-2.0
package desk

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

// answerBatteryPrompt produces a scripted response for a desk battery prompt,
// reading the revealed stimulus exactly as a participant would: choosing l/r
// from the shown arrow and echoing digit spans (reversed when required).
func answerBatteryPrompt(p BatteryPrompt) (string, int) {
	switch p.Kind {
	case "choice_rt":
		if runes := []rune(p.Stimulus); len(runes) > 0 && runes[0] == '◀' {
			return "l", 300
		}
		return "r", 300
	case "simple_rt":
		return "", 300
	case "memorize":
		var digits strings.Builder
		for _, r := range p.Stimulus {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			}
		}
		s := digits.String()
		if strings.Contains(p.Stimulus, "REVERSE") {
			b := []byte(s)
			for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
				b[i], b[j] = b[j], b[i]
			}
			s = string(b)
		}
		return s, 0
	}
	return "", 0
}

func TestBatteryStartRequiresKnownProfile(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "battery.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := New(ctx, s)
	if _, err := d.BatteryStart("missing"); err == nil {
		t.Fatal("expected error for unknown profile")
	}
	// No store: guarded like Snapshot.
	empty := New(ctx, nil)
	if _, err := empty.BatteryStart("reference"); err == nil {
		t.Fatal("expected error when store is unavailable")
	}
}

func TestBatteryRunPersistsCapacityReadings(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "battery.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProfile(ctx, store.Profile{ID: "reference", Name: "Reference"}); err != nil {
		t.Fatal(err)
	}
	d := New(ctx, s)

	prompt, err := d.BatteryStart("reference")
	if err != nil {
		t.Fatalf("BatteryStart: %v", err)
	}
	if prompt.Kind == "" || !prompt.FirstOfTask {
		t.Fatalf("unexpected first prompt: %+v", prompt)
	}

	var final BatteryStep
	for i := 0; ; i++ {
		if i > 500 {
			t.Fatal("battery did not terminate")
		}
		text, latency := answerBatteryPrompt(prompt)
		step, err := d.BatterySubmit(text, latency)
		if err != nil {
			t.Fatalf("BatterySubmit: %v", err)
		}
		if step.Done {
			final = step
			break
		}
		prompt = step.Prompt
	}

	if len(final.Results) != 4 {
		t.Fatalf("want 4 results, got %d", len(final.Results))
	}
	if final.AssessmentID == "" {
		t.Fatal("completed battery should carry an assessment id")
	}
	for _, r := range final.Results {
		if r.Normalized < 0 || r.Normalized > 1 {
			t.Fatalf("result %s out of range: %v", r.TaskID, r.Normalized)
		}
	}

	readings, err := s.Readings(ctx, "reference", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 4 {
		t.Fatalf("want 4 persisted readings, got %d", len(readings))
	}
	for _, r := range readings {
		if r.Axis != scoring.Capacity || r.Provenance != scoring.Battery {
			t.Fatalf("reading not capacity/battery: %+v", r.Reading)
		}
	}
	// Session is cleared after completion.
	if d.battery != nil {
		t.Fatal("battery state should be cleared after completion")
	}
	// A second submit with no active session is rejected.
	if _, err := d.BatterySubmit("", 0); err == nil {
		t.Fatal("expected error submitting with no session")
	}
}

func TestBatteryCancelClearsSession(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "battery.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProfile(ctx, store.Profile{ID: "reference", Name: "Reference"}); err != nil {
		t.Fatal(err)
	}
	d := New(ctx, s)
	if _, err := d.BatteryStart("reference"); err != nil {
		t.Fatalf("BatteryStart: %v", err)
	}
	if err := d.BatteryCancel(); err != nil {
		t.Fatalf("BatteryCancel: %v", err)
	}
	if d.battery != nil {
		t.Fatal("battery state should be nil after cancel")
	}
	// Cancel with no active session is a no-op.
	if err := d.BatteryCancel(); err != nil {
		t.Fatalf("BatteryCancel no-op: %v", err)
	}
}
