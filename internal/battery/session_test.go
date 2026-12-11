// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

// driveSession plays the battery through the stepwise Session with scripted
// answers, mirroring the scriptPresenter approach in battery_test.go but through
// the Start/Submit surface a GUI uses. It answers each prompt by kind: timed
// stimuli get a fixed latency, choice stimuli answer correctly by reading the
// revealed symbol, and span stimuli echo the digits (reversed when required).
func driveSession(t *testing.T, s *Session, rtLatency time.Duration) []TaskResult {
	t.Helper()
	prompt, err := s.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for {
		text, latency := scriptedAnswer(prompt, rtLatency)
		step, err := s.Submit(text, latency)
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if step.Done {
			return step.Results
		}
		prompt = step.Prompt
	}
}

func scriptedAnswer(p Prompt, rtLatency time.Duration) (string, time.Duration) {
	switch p.Kind {
	case KindChoiceRT:
		text := "r"
		if len(p.Stimulus) > 0 && []rune(p.Stimulus)[0] == '◀' {
			text = "l"
		}
		return text, rtLatency
	case KindSimpleRT:
		return "", rtLatency
	case KindMemorize:
		digits := onlyDigits(p.Stimulus)
		if strings.Contains(p.Stimulus, "REVERSE") {
			digits = reverseDigits(digits)
		}
		return digits, 0
	}
	return "", 0
}

func TestSessionDrivesStandardBattery(t *testing.T) {
	s := NewSession(rand.New(rand.NewSource(7)), Standard(), WithSleep(func(time.Duration) {}))
	results := driveSession(t, s, 300*time.Millisecond)
	if len(results) != 4 {
		t.Fatalf("want 4 task results, got %d", len(results))
	}
	wantDims := map[string]bool{
		"reaction_time":               false,
		"processing_speed":            false,
		"working_memory":              false,
		"working_memory_manipulation": false,
	}
	for _, r := range results {
		if r.Axis != scoring.Capacity || r.Kind != scoring.RawCapacity {
			t.Fatalf("result %s not capacity/raw: %+v", r.TaskID, r)
		}
		if r.Normalized < 0 || r.Normalized > 1 {
			t.Fatalf("result %s normalized out of range: %v", r.TaskID, r.Normalized)
		}
		if _, ok := wantDims[r.Dimension]; !ok {
			t.Fatalf("unexpected dimension %q", r.Dimension)
		}
		wantDims[r.Dimension] = true
	}
	for dim, seen := range wantDims {
		if !seen {
			t.Fatalf("missing dimension %q in results", dim)
		}
	}
}

func TestSessionPromptShapeAndFirstOfTask(t *testing.T) {
	s := NewSession(rand.New(rand.NewSource(1)), Standard(), WithSleep(func(time.Duration) {}))
	prompt, err := s.Start()
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// The very first prompt heads the simple-RT task.
	if prompt.Kind != KindSimpleRT || !prompt.Timed {
		t.Fatalf("first prompt should be a timed simple RT: %+v", prompt)
	}
	if !prompt.FirstOfTask || prompt.Instructions == "" || prompt.TaskName == "" {
		t.Fatalf("first prompt should carry task heading: %+v", prompt)
	}
	// Advance one trial within the same task: still simple RT, no longer first.
	step, err := s.Submit("", 300*time.Millisecond)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if step.Done {
		t.Fatal("battery ended after a single trial")
	}
	if step.Prompt.Kind != KindSimpleRT || step.Prompt.FirstOfTask {
		t.Fatalf("second trial should be simple RT and not first-of-task: %+v", step.Prompt)
	}
	s.Cancel()
}

func TestSessionCancelUnblocksAndRejects(t *testing.T) {
	s := NewSession(rand.New(rand.NewSource(2)), Standard(), WithSleep(func(time.Duration) {}))
	if _, err := s.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	s.Cancel()
	if _, err := s.Submit("", 0); err != ErrCanceled {
		t.Fatalf("Submit after Cancel: got %v, want ErrCanceled", err)
	}
	// Cancel is idempotent.
	s.Cancel()
}

func TestSessionResultsPersistThroughToReadings(t *testing.T) {
	s := NewSession(rand.New(rand.NewSource(9)), Standard(), WithSleep(func(time.Duration) {}))
	results := driveSession(t, s, 300*time.Millisecond)
	at := time.Unix(2000, 0).UTC()
	a, readings := ToReadings("ref", "battery-session-1", results, at)
	if a.Source != string(scoring.Battery) || a.Instrument != Instrument {
		t.Fatalf("assessment meta wrong: %+v", a)
	}
	if len(readings) != 4 {
		t.Fatalf("want 4 readings, got %d", len(readings))
	}
	for _, r := range readings {
		if r.Axis != scoring.Capacity || r.Provenance != scoring.Battery {
			t.Fatalf("reading not capacity/battery: %+v", r.Reading)
		}
	}
}
