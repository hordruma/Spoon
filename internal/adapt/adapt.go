// SPDX-License-Identifier: Apache-2.0

// Package adapt implements Spoon's profile-driven adaptation engine (M5).
//
// Adapters read the *deployment* axis of a cognitive profile and scaffold the
// agent loop where real-world execution is impaired, while leaving strong
// machinery alone (IMPLEMENTATION_PLAN §0.2). They never manage emotional state;
// friction is added only at the irreversible-action boundary (§0.4).
//
// Polarity note. Stored deployment readings are "spared-ness": 1.0 = fully
// spared, 0.0 = maximally impaired. Support *need* is therefore 1 - spared, and
// it is presence-based: a reading of exactly 0.0 (maximal impairment on an
// inverted T-score scale) is a real datum that must trigger maximal support,
// not be mistaken for "no data". This package keys off reading presence so
// that case is handled correctly.
package adapt

import (
	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/profile/scoring"
)

// SupportThreshold is the minimum support-need at which an adapter activates.
// Below it the profile is considered spared enough that Spoon should stay out of
// the way.
const SupportThreshold = 0.5

// Support is the deployment-axis support-need vector. Each field is in [0,1]:
// 0 = no support needed, 1 = maximal. A field is only set when a corresponding
// deployment reading exists (see the polarity note above).
type Support struct {
	Attention      float64
	Initiation     float64
	TaskMonitoring float64
	WorkingMemory  float64
	Impulsivity    float64
}

// FromReadings builds a Support vector from stored readings. For each mapped
// deployment dimension it selects the authoritative reading (scoring.Effective,
// executive kind) and converts spared-ness to support-need (1 - value).
func FromReadings(readings []scoring.Reading) Support {
	byDim := map[string][]scoring.Reading{}
	for _, r := range readings {
		if r.Axis != scoring.Deployment {
			continue
		}
		byDim[r.Dimension] = append(byDim[r.Dimension], r)
	}
	need := func(dim string) float64 {
		rs, ok := byDim[dim]
		if !ok {
			return 0
		}
		eff, err := scoring.Effective(rs, scoring.Deployment, scoring.Executive)
		if err != nil {
			return 0
		}
		return clamp01(1 - eff.Value)
	}
	return Support{
		Attention:      need("attention"),
		Initiation:     need("initiation"),
		TaskMonitoring: need("task_monitoring"),
		WorkingMemory:  need("working_memory"),
		// Emotional dysregulation collapses into the impulsivity guard (§0.4).
		Impulsivity: maxf(need("inhibition"), need("emotional_regulation")),
	}
}

// Adapters returns the profile-driven adapters that are active for this support
// vector, ready to register on the engine alongside the baseline risk gate. An
// empty slice means the profile is spared enough that no scaffolding applies.
func (s Support) Adapters() []engine.Adapter {
	var out []engine.Adapter
	if s.Impulsivity >= SupportThreshold {
		out = append(out, &impulsivityAdapter{need: s.Impulsivity})
	}
	if s.TaskMonitoring >= SupportThreshold {
		out = append(out, &verificationAdapter{need: s.TaskMonitoring})
	}
	if s.WorkingMemory >= SupportThreshold {
		out = append(out, &reAnchorAdapter{need: s.WorkingMemory})
	}
	if s.Initiation >= SupportThreshold {
		out = append(out, &initiationAdapter{need: s.Initiation})
	}
	return out
}

// ActiveSummary describes one active adapter for `spoon adapt` and stats.
type ActiveSummary struct {
	Adapter   string  `json:"adapter"`
	Dimension string  `json:"dimension"`
	Need      float64 `json:"need"`
	Effect    string  `json:"effect"`
}

// Summary reports which adapters are active and why, without running the loop.
func (s Support) Summary() []ActiveSummary {
	var out []ActiveSummary
	add := func(active bool, name, dim string, need float64, effect string) {
		if active {
			out = append(out, ActiveSummary{name, dim, round2(need), effect})
		}
	}
	add(s.Impulsivity >= SupportThreshold, "impulsivity-guard", "inhibition/emotional_regulation", s.Impulsivity, "cooldown before destructive actions")
	add(s.TaskMonitoring >= SupportThreshold, "verification", "task_monitoring", s.TaskMonitoring, "prime a pre-action self-check that cites the specific changes")
	add(s.WorkingMemory >= SupportThreshold, "re-anchor", "working_memory", s.WorkingMemory, "re-state the goal on drift / after errors")
	add(s.Initiation >= SupportThreshold, "initiation", "initiation", s.Initiation, "name the smallest concrete first step")
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}
