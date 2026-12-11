// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

// NOTE ON NORMS. The value→[0,1] mappings below are documented, defensible
// approximations, not validated population norms — the placeholder bounds used
// until data accumulates. They live in DefaultNorms (norms.go), and once enough
// samples exist for a task, battery.Renormalize replaces its bounds with
// data-derived percentiles (M6) without touching this task logic. A battery
// reading is capacity-only and provenance gamified_battery, so even a mis-scaled
// value can never suppress real-world deployment support.

// -- Simple reaction time -----------------------------------------------------

type simpleReactionTime struct{}

func (simpleReactionTime) ID() string        { return "simple_rt" }
func (simpleReactionTime) Name() string      { return "Simple reaction time" }
func (simpleReactionTime) Dimension() string { return "reaction_time" }
func (simpleReactionTime) Instructions() string {
	return "When the target appears, respond as fast as you can. Do not respond before it appears."
}

const simpleRTTrials = 7

func (t simpleReactionTime) Run(p Presenter, rng *rand.Rand) (TaskResult, error) {
	var valid []time.Duration
	anticipations := 0
	for i := 0; i < simpleRTTrials; i++ {
		// Variable 1.0–2.5s foreperiod defeats anticipation.
		foreperiod := time.Duration(1000+rng.Intn(1500)) * time.Millisecond
		resp, err := p.Stimulus("● now", foreperiod)
		if err != nil {
			return TaskResult{}, err
		}
		// A response faster than 120ms is a guess, not a reaction: exclude it.
		if resp.Latency > 0 && resp.Latency < 120*time.Millisecond {
			anticipations++
			continue
		}
		valid = append(valid, resp.Latency)
	}
	median := medianDuration(valid)
	medianMs := float64(median.Milliseconds())
	// 200ms (elite) → 1.0, 500ms (slow) → 0.0.
	normalized := linNorm(medianMs, 500, 200)
	if len(valid) == 0 {
		normalized = 0
	}
	return TaskResult{
		TaskID: t.ID(), Name: t.Name(), Dimension: t.Dimension(),
		Axis: scoring.Capacity, Kind: scoring.RawCapacity,
		Raw: map[string]float64{
			"median_rt_ms":  medianMs,
			"valid_trials":  float64(len(valid)),
			"anticipations": float64(anticipations),
		},
		Normalized: normalized,
	}, nil
}

// -- Choice reaction time (processing speed) ----------------------------------

type choiceReactionTime struct{}

func (choiceReactionTime) ID() string        { return "choice_rt" }
func (choiceReactionTime) Name() string      { return "Choice reaction time" }
func (choiceReactionTime) Dimension() string { return "processing_speed" }
func (choiceReactionTime) Instructions() string {
	return "Press l for a left arrow (◀) and r for a right arrow (▶), as fast and accurately as you can."
}

const choiceRTTrials = 12

func (t choiceReactionTime) Run(p Presenter, rng *rand.Rand) (TaskResult, error) {
	correct := 0
	var correctLatencies []time.Duration
	for i := 0; i < choiceRTTrials; i++ {
		left := rng.Intn(2) == 0
		symbol, want := "▶", "r"
		if left {
			symbol, want = "◀", "l"
		}
		foreperiod := time.Duration(500+rng.Intn(1000)) * time.Millisecond
		resp, err := p.Stimulus(symbol+"   (l = ◀, r = ▶)", foreperiod)
		if err != nil {
			return TaskResult{}, err
		}
		if strings.EqualFold(strings.TrimSpace(resp.Text), want) {
			correct++
			correctLatencies = append(correctLatencies, resp.Latency)
		}
	}
	accuracy := float64(correct) / float64(choiceRTTrials)
	median := medianDuration(correctLatencies)
	medianMs := float64(median.Milliseconds())
	// 350ms → 1.0, 900ms → 0.0, discounted by accuracy so fast-but-wrong scores low.
	speed := linNorm(medianMs, 900, 350)
	normalized := clamp01(accuracy * speed)
	return TaskResult{
		TaskID: t.ID(), Name: t.Name(), Dimension: t.Dimension(),
		Axis: scoring.Capacity, Kind: scoring.RawCapacity,
		Raw: map[string]float64{
			"accuracy":     accuracy,
			"median_rt_ms": medianMs,
			"correct":      float64(correct),
			"total":        float64(choiceRTTrials),
		},
		Normalized: normalized,
	}, nil
}

// -- Digit span (working memory) ----------------------------------------------

type digitSpan struct{ backward bool }

func (d digitSpan) ID() string {
	if d.backward {
		return "digit_span_backward"
	}
	return "digit_span_forward"
}
func (d digitSpan) Name() string {
	if d.backward {
		return "Backward digit span"
	}
	return "Forward digit span"
}
func (d digitSpan) Dimension() string {
	if d.backward {
		return "working_memory_manipulation"
	}
	return "working_memory"
}
func (d digitSpan) Instructions() string {
	if d.backward {
		return "Memorize the digits, then type them back in REVERSE order (no spaces needed)."
	}
	return "Memorize the digits, then type them back in the same order (no spaces needed)."
}

const (
	digitSpanStart     = 3
	digitSpanMax       = 9
	digitSpanPerLevel  = 2
	digitSpanFwdWorst  = 2.0 // span 2 → 0.0
	digitSpanFwdBest   = 8.0 // span 8 → 1.0
	digitSpanBackWorst = 1.0
	digitSpanBackBest  = 7.0
)

func (d digitSpan) Run(p Presenter, rng *rand.Rand) (TaskResult, error) {
	maxSpan := 0
	trials := 0
	for length := digitSpanStart; length <= digitSpanMax; length++ {
		levelCorrect := 0
		for k := 0; k < digitSpanPerLevel; k++ {
			trials++
			seq := randomDigits(rng, length)
			expected := seq
			if d.backward {
				expected = reverseDigits(seq)
			}
			verb := "in order"
			if d.backward {
				verb = "in REVERSE"
			}
			prompt := fmt.Sprintf("Memorize then type %s: %s", verb, spaced(seq))
			resp, err := p.Stimulus(prompt, 0)
			if err != nil {
				return TaskResult{}, err
			}
			if digitsEqual(resp.Text, expected) {
				levelCorrect++
			}
		}
		if levelCorrect == 0 {
			break // both trials failed at this level: stop.
		}
		maxSpan = length
	}
	worst, best := digitSpanFwdWorst, digitSpanFwdBest
	if d.backward {
		worst, best = digitSpanBackWorst, digitSpanBackBest
	}
	return TaskResult{
		TaskID: d.ID(), Name: d.Name(), Dimension: d.Dimension(),
		Axis: scoring.Capacity, Kind: scoring.RawCapacity,
		Raw: map[string]float64{
			"max_span": float64(maxSpan),
			"trials":   float64(trials),
		},
		Normalized: linNorm(float64(maxSpan), worst, best),
	}, nil
}

func randomDigits(rng *rand.Rand, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(byte('1' + rng.Intn(9))) // 1..9, avoiding 0 for clarity
	}
	return b.String()
}

func reverseDigits(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

func spaced(s string) string {
	parts := make([]string, len(s))
	for i := range s {
		parts[i] = string(s[i])
	}
	return strings.Join(parts, " ")
}

// digitsEqual compares two responses by their digit content only, so spaces,
// commas, or other separators a participant types do not count against them.
func digitsEqual(got, want string) bool {
	return onlyDigits(got) == onlyDigits(want)
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
