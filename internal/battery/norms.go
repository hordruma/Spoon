// SPDX-License-Identifier: Apache-2.0

package battery

import "sort"

// NormSpec is the normalization bound for one task's primary metric: the raw
// value that maps to 0 (Worst) and the value that maps to 1 (Best). Direction is
// encoded by their order — for reaction time Best < Worst (faster is better);
// for span Best > Worst (longer is better).
type NormSpec struct {
	Metric string
	Worst  float64
	Best   float64
}

// Norms maps a task id to the bounds used to normalize it. A missing entry means
// "use the task's built-in default".
type Norms map[string]NormSpec

// DefaultMinSamples is the minimum accumulated samples before a data-derived norm
// replaces the placeholder default for a task.
const DefaultMinSamples = 8

// DefaultNorms returns the placeholder linear bounds baked into the tasks. It is
// the single source of truth for those bounds: Renormalize(results, DefaultNorms)
// reproduces each task's own Normalized value (guarded by a test), so applying a
// data-derived Norms only changes the tasks whose bounds were actually re-derived.
func DefaultNorms() Norms {
	return Norms{
		"simple_rt":           {Metric: "median_rt_ms", Worst: 500, Best: 200},
		"choice_rt":           {Metric: "median_rt_ms", Worst: 900, Best: 350},
		"digit_span_forward":  {Metric: "max_span", Worst: digitSpanFwdWorst, Best: digitSpanFwdBest},
		"digit_span_backward": {Metric: "max_span", Worst: digitSpanBackWorst, Best: digitSpanBackBest},
	}
}

// PrimaryMetric returns the raw metric a task normalizes from (the one whose
// accumulated distribution drives its data-derived norm).
func PrimaryMetric(taskID string) (string, bool) {
	spec, ok := DefaultNorms()[taskID]
	return spec.Metric, ok
}

// renormalizers recompute a task's normalized value from its raw metrics under a
// given NormSpec. Each faithfully mirrors the task's own inline computation so
// that DefaultNorms reproduces the task output exactly (see norms_test.go).
var renormalizers = map[string]func(raw map[string]float64, spec NormSpec) float64{
	"simple_rt": func(raw map[string]float64, spec NormSpec) float64 {
		if raw["valid_trials"] == 0 {
			return 0
		}
		return linNorm(raw["median_rt_ms"], spec.Worst, spec.Best)
	},
	"choice_rt": func(raw map[string]float64, spec NormSpec) float64 {
		return clamp01(raw["accuracy"] * linNorm(raw["median_rt_ms"], spec.Worst, spec.Best))
	},
	"digit_span_forward": func(raw map[string]float64, spec NormSpec) float64 {
		return linNorm(raw["max_span"], spec.Worst, spec.Best)
	},
	"digit_span_backward": func(raw map[string]float64, spec NormSpec) float64 {
		return linNorm(raw["max_span"], spec.Worst, spec.Best)
	},
}

// Renormalize returns a copy of results with each task's Normalized value
// recomputed under norms. Tasks with no entry in norms (or no renormalizer) keep
// their original value.
func Renormalize(results []TaskResult, norms Norms) []TaskResult {
	out := append([]TaskResult(nil), results...)
	for i := range out {
		spec, ok := norms[out[i].TaskID]
		if !ok {
			continue
		}
		fn, ok := renormalizers[out[i].TaskID]
		if !ok {
			continue
		}
		out[i].Normalized = fn(out[i].Raw, spec)
	}
	return out
}

// DeriveSpec derives a data-driven NormSpec from accumulated samples, preserving
// the default's direction and metric. It maps the 10th/90th percentiles of the
// samples to the Worst/Best bounds (robust to outliers). It returns the default
// (ok=false) when there are too few samples or the distribution is degenerate.
func DeriveSpec(def NormSpec, samples []float64, minSamples int) (NormSpec, bool) {
	if len(samples) < minSamples {
		return def, false
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	lo, hi := percentile(sorted, 0.10), percentile(sorted, 0.90)
	if lo == hi {
		return def, false
	}
	spec := NormSpec{Metric: def.Metric}
	if def.Best <= def.Worst {
		// Lower-is-better (reaction time): best = the fast (low) percentile.
		spec.Best, spec.Worst = lo, hi
	} else {
		// Higher-is-better (span): best = the high percentile.
		spec.Best, spec.Worst = hi, lo
	}
	return spec, true
}

// DeriveNorms derives a norm per task from samplesByTask, falling back to each
// task's default where evidence is insufficient.
func DeriveNorms(defaults Norms, samplesByTask map[string][]float64, minSamples int) Norms {
	out := make(Norms, len(defaults))
	for taskID, def := range defaults {
		spec, _ := DeriveSpec(def, samplesByTask[taskID], minSamples)
		out[taskID] = spec
	}
	return out
}

// percentile returns the q-quantile (0..1) of an already-sorted slice by nearest
// rank. sorted must be non-empty.
func percentile(sorted []float64, q float64) float64 {
	idx := int(q*float64(len(sorted)-1) + 0.5)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
