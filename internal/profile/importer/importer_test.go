// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"math"
	"testing"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

func TestBRIEFADeploymentImpairment(t *testing.T) {
	_, readings, err := Map("p", "a", Document{Instrument: "brief-a", Scores: map[string]float64{"working_memory_t": 80, "task_monitor_t": 75}})
	if err != nil || len(readings) != 2 {
		t.Fatalf("readings=%+v err=%v", readings, err)
	}
	for _, r := range readings {
		if r.Axis != scoring.Deployment || r.Provenance != scoring.Clinical || r.Value > .11 {
			t.Fatalf("reading=%+v", r)
		}
	}
}

func TestDigitSpanCapacity(t *testing.T) {
	_, r, err := Map("p", "a", Document{Instrument: "WAIS-IV Digit Span", Scores: map[string]float64{"digit_span_percentile": 85}})
	if err != nil || len(r) != 1 || r[0].Axis != scoring.Capacity || r[0].Value != .85 {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestUnknownScoreFailsLoud(t *testing.T) {
	_, _, err := Map("p", "a", Document{Instrument: "BRIEF-A", Scores: map[string]float64{"mystery": 50}})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestMOXOPerformancePercentilePolarity(t *testing.T) {
	// A poor impulse-control performance (10th percentile) must store as impaired
	// (low spared-ness), not spared.
	_, readings, err := Map("p", "a", Document{Instrument: "MOXO", Scores: map[string]float64{"impulsivity_percentile": 10}})
	if err != nil || len(readings) != 1 {
		t.Fatalf("readings=%+v err=%v", readings, err)
	}
	r := readings[0]
	if r.Dimension != "impulsivity" || r.Axis != scoring.Deployment {
		t.Fatalf("unexpected reading %+v", r.Reading)
	}
	if r.Value > 0.11 {
		t.Fatalf("10th-percentile performance must store impaired (~0.10), got %.2f", r.Value)
	}
}

func TestCNSVSExecutiveConstructsAreDeployment(t *testing.T) {
	_, readings, err := Map("p", "a", Document{Instrument: "CNSVS", Scores: map[string]float64{
		"executive_function_percentile": 15, "processing_speed_percentile": 80,
	}})
	if err != nil {
		t.Fatal(err)
	}
	axis := map[string]scoring.Axis{}
	for _, r := range readings {
		axis[r.Dimension] = r.Axis
	}
	if axis["executive_function"] != scoring.Deployment {
		t.Errorf("executive_function should be deployment, got %q", axis["executive_function"])
	}
	if axis["processing_speed"] != scoring.Capacity {
		t.Errorf("processing_speed should stay capacity, got %q", axis["processing_speed"])
	}
}

func TestNonFiniteScoresFailLoud(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, _, err := Map("p", "a", Document{Instrument: "BRIEF-A", Scores: map[string]float64{"working_memory_t": v}}); err == nil {
			t.Errorf("templated import accepted non-finite %v", v)
		}
		doc := Document{Instrument: "generic", Readings: []GenericReading{{Dimension: "attention", Axis: scoring.Deployment, Value: v}}}
		if _, _, err := Map("p", "a", doc); err == nil {
			t.Errorf("generic import accepted non-finite %v", v)
		}
	}
}

func TestAllRequiredTemplatesAvailable(t *testing.T) {
	want := []string{"CNSVS", "MOXO", "WCST", "CAARS", "BRIEF-A", "WAIS-IV Digit Span", "Sheehan Disability Scale", "generic"}
	got := Available()
	for _, name := range want {
		found := false
		for _, candidate := range got {
			if candidate == name {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %s", name)
		}
	}
}
