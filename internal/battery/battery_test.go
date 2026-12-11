// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

// scriptPresenter is a deterministic participant. It classifies each stimulus by
// its prompt and answers according to the configured performance, so scoring can
// be asserted exactly without real timing or input.
type scriptPresenter struct {
	rtLatency     time.Duration // latency returned for timed stimuli
	choiceCorrect bool          // answer the choice task correctly
	maxSpan       int           // recall digit spans up to this length, then fail
}

func (s *scriptPresenter) Instruct(string, string) {}

func (s *scriptPresenter) Stimulus(prompt string, _ time.Duration) (Response, error) {
	switch {
	case strings.Contains(prompt, "◀") || strings.Contains(prompt, "▶"):
		text := ""
		if s.choiceCorrect {
			if strings.HasPrefix(prompt, "◀") {
				text = "l"
			} else {
				text = "r"
			}
		}
		return Response{Text: text, Latency: s.rtLatency}, nil
	case strings.Contains(prompt, "●"):
		return Response{Latency: s.rtLatency}, nil
	case strings.Contains(prompt, "Memorize"):
		digits := onlyDigits(prompt)
		if len(digits) > s.maxSpan {
			return Response{Text: "0"}, nil // deliberately wrong
		}
		if strings.Contains(prompt, "REVERSE") {
			digits = reverseDigits(digits)
		}
		return Response{Text: digits}, nil
	}
	return Response{}, nil
}

func approx(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("got %.4f, want ~%.4f", got, want)
	}
}

func TestSimpleReactionTimeScoring(t *testing.T) {
	p := &scriptPresenter{rtLatency: 250 * time.Millisecond}
	res, err := simpleReactionTime{}.Run(p, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Dimension != "reaction_time" || res.Axis != scoring.Capacity || res.Kind != scoring.RawCapacity {
		t.Fatalf("unexpected result meta: %+v", res)
	}
	approx(t, res.Normalized, 0.8333) // linNorm(250,500,200)
	if res.Raw["valid_trials"] != simpleRTTrials {
		t.Fatalf("valid_trials = %v", res.Raw["valid_trials"])
	}
}

func TestSimpleReactionTimeExcludesAnticipations(t *testing.T) {
	p := &scriptPresenter{rtLatency: 50 * time.Millisecond} // all guesses
	res, err := simpleReactionTime{}.Run(p, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Raw["anticipations"] != simpleRTTrials || res.Raw["valid_trials"] != 0 {
		t.Fatalf("anticipation handling wrong: %+v", res.Raw)
	}
	if res.Normalized != 0 {
		t.Fatalf("all-anticipation run should score 0, got %.3f", res.Normalized)
	}
}

func TestChoiceReactionTimeScoring(t *testing.T) {
	p := &scriptPresenter{rtLatency: 400 * time.Millisecond, choiceCorrect: true}
	res, err := choiceReactionTime{}.Run(p, rand.New(rand.NewSource(2)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Dimension != "processing_speed" {
		t.Fatalf("dimension = %s", res.Dimension)
	}
	approx(t, res.Raw["accuracy"], 1.0)
	approx(t, res.Normalized, 0.9091) // 1.0 * linNorm(400,900,350)
}

func TestChoiceReactionTimeWrongScoresZero(t *testing.T) {
	p := &scriptPresenter{rtLatency: 400 * time.Millisecond, choiceCorrect: false}
	res, _ := choiceReactionTime{}.Run(p, rand.New(rand.NewSource(2)))
	if res.Normalized != 0 || res.Raw["accuracy"] != 0 {
		t.Fatalf("all-wrong run should score 0, got %+v", res)
	}
}

func TestForwardDigitSpanScoring(t *testing.T) {
	p := &scriptPresenter{maxSpan: 5}
	res, err := digitSpan{}.Run(p, rand.New(rand.NewSource(3)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Dimension != "working_memory" {
		t.Fatalf("dimension = %s", res.Dimension)
	}
	if res.Raw["max_span"] != 5 {
		t.Fatalf("max_span = %v, want 5", res.Raw["max_span"])
	}
	approx(t, res.Normalized, 0.5) // linNorm(5,2,8)
}

func TestBackwardDigitSpanScoring(t *testing.T) {
	p := &scriptPresenter{maxSpan: 5}
	res, err := digitSpan{backward: true}.Run(p, rand.New(rand.NewSource(3)))
	if err != nil {
		t.Fatal(err)
	}
	if res.Dimension != "working_memory_manipulation" {
		t.Fatalf("dimension = %s", res.Dimension)
	}
	approx(t, res.Normalized, 0.6667) // linNorm(5,1,7)
}

func TestStandardBatteryAndPersistenceShape(t *testing.T) {
	p := &scriptPresenter{rtLatency: 300 * time.Millisecond, choiceCorrect: true, maxSpan: 6}
	results, err := Run(p, rand.New(rand.NewSource(7)), Standard())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("want 4 task results, got %d", len(results))
	}
	at := time.Unix(1000, 0).UTC()
	a, readings := ToReadings("ref", "battery-1", results, at)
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
	// A battery reading is authoritative for raw capacity when nothing clinical exists.
	eff, err := scoring.Effective([]scoring.Reading{readings[0].Reading}, scoring.Capacity, scoring.RawCapacity)
	if err != nil || eff.Provenance != scoring.Battery {
		t.Fatalf("Effective did not select battery reading: %+v err=%v", eff, err)
	}
}
