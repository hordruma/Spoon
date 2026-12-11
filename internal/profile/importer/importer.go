// SPDX-License-Identifier: Apache-2.0

// Package importer maps guided clinical/self-report entries into two-axis readings.
package importer

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

type Document struct {
	Instrument string             `json:"instrument"`
	AssessedAt time.Time          `json:"assessed_at"`
	Notes      string             `json:"notes"`
	Scores     map[string]float64 `json:"scores"`
	Readings   []GenericReading   `json:"readings,omitempty"`
}

type GenericReading struct {
	Dimension  string             `json:"dimension"`
	Axis       scoring.Axis       `json:"axis"`
	Provenance scoring.Provenance `json:"provenance"`
	Value      float64            `json:"value"`
}

type scale int

const (
	percentile scale = iota
	inversePercentile
	impairmentT
	sheehanTotal
)

type mapping struct {
	dimension string
	axis      scoring.Axis
	scale     scale
}

var templates = map[string]map[string]mapping{
	"CNSVS": {
		// Raw-capacity constructs the direct test measures validly stay on the
		// capacity axis (IMPLEMENTATION_PLAN §0.1: battery/direct-test authority
		// is limited to WM span, processing speed, and reaction time).
		"composite_memory_percentile": {"memory", scoring.Capacity, percentile},
		"processing_speed_percentile": {"processing_speed", scoring.Capacity, percentile}, "reaction_time_percentile": {"reaction_time", scoring.Capacity, percentile},
		// Executive constructs are deployment-side even when measured by a direct
		// test: a quiet-room score flatters real-world executive function, so
		// these must not carry raw-capacity authority (§0.1).
		"executive_function_percentile":    {"executive_function", scoring.Deployment, percentile},
		"cognitive_flexibility_percentile": {"cognitive_flexibility", scoring.Deployment, percentile},
	},
	"MOXO": {
		// Every MOXO d-CPT Norm-Comparison score is a *performance* percentile
		// where higher = better (fewer impulsive/hyper responses), so all four map
		// straight to spared-ness. (They are NOT symptom percentiles; using an
		// inverse scale here would store the polarity backwards — a low performer
		// would read as spared.)
		"attention_percentile": {"attention", scoring.Deployment, percentile}, "timing_percentile": {"timing", scoring.Deployment, percentile},
		"impulsivity_percentile": {"impulsivity", scoring.Deployment, percentile}, "hyperactivity_percentile": {"hyperactivity", scoring.Deployment, percentile},
	},
	"WCST": {
		"categories_completed_percentile": {"cognitive_flexibility", scoring.Capacity, percentile}, "perseverative_errors_percentile": {"reactive_shifting", scoring.Deployment, inversePercentile},
	},
	"CAARS": {
		"inattention_t": {"attention", scoring.Deployment, impairmentT}, "hyperactivity_t": {"hyperactivity", scoring.Deployment, impairmentT},
		"impulsivity_t": {"impulsivity", scoring.Deployment, impairmentT}, "self_concept_t": {"self_monitoring", scoring.Deployment, impairmentT},
	},
	"BRIEF-A": {
		"inhibit_t": {"inhibition", scoring.Deployment, impairmentT}, "shift_t": {"reactive_shifting", scoring.Deployment, impairmentT},
		"emotional_control_t": {"emotional_regulation", scoring.Deployment, impairmentT}, "initiate_t": {"initiation", scoring.Deployment, impairmentT},
		"working_memory_t": {"working_memory", scoring.Deployment, impairmentT}, "plan_organize_t": {"planning", scoring.Deployment, impairmentT},
		"task_monitor_t": {"task_monitoring", scoring.Deployment, impairmentT}, "organization_materials_t": {"organization", scoring.Deployment, impairmentT},
	},
	"WAIS-IV Digit Span":       {"digit_span_percentile": {"working_memory", scoring.Capacity, percentile}},
	"Sheehan Disability Scale": {"total": {"global_functioning", scoring.Deployment, sheehanTotal}},
}

func Available() []string {
	out := []string{"generic"}
	for name := range templates {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Map validates and converts a guided document. Values are normalised to [0,1]
// where higher means stronger functioning/capacity; impairment scales invert.
func Map(profileID, assessmentID string, doc Document) (store.Assessment, []store.StoredReading, error) {
	if profileID == "" || assessmentID == "" {
		return store.Assessment{}, nil, errors.New("profile and assessment ids are required")
	}
	name := canonicalInstrument(doc.Instrument)
	assessed := doc.AssessedAt
	if assessed.IsZero() {
		assessed = time.Now().UTC()
	}
	a := store.Assessment{ID: assessmentID, ProfileID: profileID, Instrument: name, Source: string(scoring.Clinical), AssessedAt: assessed, Notes: doc.Notes}
	if strings.EqualFold(name, "generic") {
		if len(doc.Readings) == 0 {
			return a, nil, errors.New("generic import requires readings")
		}
		out := make([]store.StoredReading, 0, len(doc.Readings))
		for i, r := range doc.Readings {
			if r.Dimension == "" || (r.Axis != scoring.Capacity && r.Axis != scoring.Deployment) || !finite(r.Value) || r.Value < 0 || r.Value > 1 {
				return a, nil, fmt.Errorf("invalid generic reading %d", i)
			}
			if r.Provenance == "" {
				r.Provenance = scoring.Clinical
			}
			out = append(out, store.StoredReading{ID: fmt.Sprintf("%s-%d", assessmentID, i+1), Reading: scoring.Reading{Dimension: r.Dimension, Axis: r.Axis, Provenance: r.Provenance, Value: r.Value, RecordedAt: assessed}})
		}
		return a, out, nil
	}
	template, ok := templates[name]
	if !ok {
		return a, nil, fmt.Errorf("unsupported instrument %q", doc.Instrument)
	}
	if len(doc.Scores) == 0 {
		return a, nil, errors.New("import requires scores")
	}
	keys := make([]string, 0, len(doc.Scores))
	for key := range doc.Scores {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]store.StoredReading, 0, len(keys))
	for i, key := range keys {
		m, ok := template[key]
		if !ok {
			return a, nil, fmt.Errorf("%s: unsupported score %q", name, key)
		}
		value, err := normalise(doc.Scores[key], m.scale)
		if err != nil {
			return a, nil, fmt.Errorf("%s %s: %w", name, key, err)
		}
		out = append(out, store.StoredReading{ID: fmt.Sprintf("%s-%d", assessmentID, i+1), Reading: scoring.Reading{Dimension: m.dimension, Axis: m.axis, Provenance: scoring.Clinical, Value: value, RecordedAt: assessed}})
	}
	return a, out, nil
}

func canonicalInstrument(name string) string {
	if strings.EqualFold(strings.TrimSpace(name), "generic") {
		return "generic"
	}
	for candidate := range templates {
		if strings.EqualFold(strings.TrimSpace(name), candidate) {
			return candidate
		}
	}
	return strings.TrimSpace(name)
}

// finite reports whether v is a usable real number: NaN and ±Inf both slip past
// naive `v < lo || v > hi` range checks (every comparison with NaN is false), so
// they must be rejected explicitly at the validation boundary.
func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func normalise(value float64, kind scale) (float64, error) {
	if !finite(value) {
		return 0, errors.New("score must be a finite number")
	}
	switch kind {
	case percentile, inversePercentile:
		if value < 0 || value > 100 {
			return 0, errors.New("percentile must be between 0 and 100")
		}
		v := value / 100
		if kind == inversePercentile {
			v = 1 - v
		}
		return v, nil
	case impairmentT:
		if value < 20 || value > 100 {
			return 0, errors.New("T score must be between 20 and 100")
		}
		return clamp(1 - (value-30)/50), nil
	case sheehanTotal:
		if value < 0 || value > 30 {
			return 0, errors.New("total must be between 0 and 30")
		}
		return 1 - value/30, nil
	default:
		return 0, errors.New("unknown scale")
	}
}
func clamp(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
