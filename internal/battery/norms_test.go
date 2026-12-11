// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// TestDefaultNormsReproduceTaskOutput is the load-bearing consistency guard: the
// renormalizers under DefaultNorms must recompute exactly what the tasks
// themselves produced, so applying data-derived norms only changes re-derived
// tasks and never silently shifts default scoring.
func TestDefaultNormsReproduceTaskOutput(t *testing.T) {
	cases := []*scriptPresenter{
		{rtLatency: 250 * time.Millisecond, choiceCorrect: true, maxSpan: 6},
		{rtLatency: 450 * time.Millisecond, choiceCorrect: true, maxSpan: 3},
		{rtLatency: 50 * time.Millisecond, choiceCorrect: false, maxSpan: 2}, // anticipations, all-wrong, min span
		{rtLatency: 300 * time.Millisecond, choiceCorrect: true, maxSpan: 9},
	}
	for i, p := range cases {
		results, err := Run(p, rand.New(rand.NewSource(int64(i+1))), Standard())
		if err != nil {
			t.Fatal(err)
		}
		re := Renormalize(results, DefaultNorms())
		for j := range results {
			if math.Abs(re[j].Normalized-results[j].Normalized) > 1e-9 {
				t.Fatalf("case %d task %s: default renorm %.6f != task %.6f",
					i, results[j].TaskID, re[j].Normalized, results[j].Normalized)
			}
		}
	}
}

func TestDeriveSpecPreservesDirection(t *testing.T) {
	// Reaction time (lower is better): best percentile must be below worst.
	rt := DefaultNorms()["simple_rt"]
	spec, ok := DeriveSpec(rt, []float64{210, 220, 230, 240, 250, 260, 280, 300, 320, 340}, DefaultMinSamples)
	if !ok || spec.Best >= spec.Worst {
		t.Fatalf("RT derived spec must keep best<worst: %+v ok=%v", spec, ok)
	}
	// Span (higher is better): best percentile must be above worst.
	span := DefaultNorms()["digit_span_forward"]
	spec2, ok := DeriveSpec(span, []float64{3, 4, 4, 5, 5, 6, 6, 7, 7, 8}, DefaultMinSamples)
	if !ok || spec2.Best <= spec2.Worst {
		t.Fatalf("span derived spec must keep best>worst: %+v ok=%v", spec2, ok)
	}
}

func TestDeriveSpecFallsBackBelowMin(t *testing.T) {
	def := DefaultNorms()["simple_rt"]
	spec, ok := DeriveSpec(def, []float64{250, 260, 270}, DefaultMinSamples)
	if ok || spec != def {
		t.Fatalf("insufficient samples must fall back to default: %+v ok=%v", spec, ok)
	}
}

func TestRenormalizeAppliesDerivedBounds(t *testing.T) {
	// A forward-span result of max_span 5 under derived bounds worst=3,best=7.
	results := []TaskResult{{TaskID: "digit_span_forward", Raw: map[string]float64{"max_span": 5}, Normalized: 0.5}}
	norms := Norms{"digit_span_forward": {Metric: "max_span", Worst: 3, Best: 7}}
	out := Renormalize(results, norms)
	// linNorm(5, 3, 7) = (5-3)/(7-3) = 0.5 — same here, so use asymmetric bounds:
	norms2 := Norms{"digit_span_forward": {Metric: "max_span", Worst: 4, Best: 6}}
	out2 := Renormalize(results, norms2)
	if math.Abs(out[0].Normalized-0.5) > 1e-9 {
		t.Fatalf("symmetric bounds: got %.4f", out[0].Normalized)
	}
	if math.Abs(out2[0].Normalized-0.5) > 1e-9 { // (5-4)/(6-4)=0.5
		t.Fatalf("bounds 4..6 at span 5: got %.4f", out2[0].Normalized)
	}
	// span 6 under 4..6 → 1.0
	results[0].Raw["max_span"] = 6
	if v := Renormalize(results, norms2)[0].Normalized; math.Abs(v-1.0) > 1e-9 {
		t.Fatalf("span 6 under 4..6 should be 1.0, got %.4f", v)
	}
}
