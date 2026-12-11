// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

// Instrument is the assessment instrument name recorded for a battery run.
const Instrument = "Spoon Quick Battery"

// DeriveNormsFromHistory loads each task's accumulated primary-metric samples
// and derives norms from them, returning the norms plus the ids of tasks whose
// norm was actually re-derived (rather than left at the default).
func DeriveNormsFromHistory(ctx context.Context, s *store.Store, profileID string) (Norms, []string, error) {
	defaults := DefaultNorms()
	samplesByTask := map[string][]float64{}
	for _, task := range Standard() {
		metric, ok := PrimaryMetric(task.ID())
		if !ok {
			continue
		}
		prior, err := s.BatterySamples(ctx, profileID, task.ID(), metric)
		if err != nil {
			return nil, nil, err
		}
		vals := make([]float64, len(prior))
		for i, p := range prior {
			vals[i] = p.Value
		}
		samplesByTask[task.ID()] = vals
	}
	norms := DeriveNorms(defaults, samplesByTask, DefaultMinSamples)
	var derived []string
	for id, def := range defaults {
		if norms[id] != def {
			derived = append(derived, id)
		}
	}
	sort.Strings(derived)
	return norms, derived, nil
}

// PersistRun is the single write path for a completed battery run, shared by
// the CLI and the desktop so every run is scored against the profile's
// data-derived norms and feeds the norm substrate. It returns the renormalized
// results plus the ids of tasks whose norms were data-derived.
func PersistRun(ctx context.Context, s *store.Store, profileID, assessmentID string, results []TaskResult, at time.Time) ([]TaskResult, []string, error) {
	norms, derived, err := DeriveNormsFromHistory(ctx, s, profileID)
	if err != nil {
		return nil, nil, err
	}
	results = Renormalize(results, norms)
	assessment, readings := ToReadings(profileID, assessmentID, results, at)
	if err := s.AddAssessment(ctx, assessment, readings); err != nil {
		return nil, nil, err
	}
	for _, r := range results {
		for metric, value := range r.Raw {
			if err := s.AddBatterySample(ctx, store.BatterySample{
				ProfileID: profileID, TaskID: r.TaskID, Metric: metric, Value: value, RecordedAt: at,
			}); err != nil {
				return nil, nil, err
			}
		}
	}
	return results, derived, nil
}

// ToReadings converts scored task results into the store shapes AddAssessment
// expects: one assessment (source gamified_battery) and one capacity-axis
// reading per task. It mirrors importer.Map so the CLI persists a battery run
// through exactly the same path as an imported clinical report.
func ToReadings(profileID, assessmentID string, results []TaskResult, at time.Time) (store.Assessment, []store.StoredReading) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	a := store.Assessment{
		ID:         assessmentID,
		ProfileID:  profileID,
		Instrument: Instrument,
		Source:     string(scoring.Battery),
		AssessedAt: at,
	}
	readings := make([]store.StoredReading, 0, len(results))
	for i, r := range results {
		readings = append(readings, store.StoredReading{
			ID: fmt.Sprintf("%s-%d", assessmentID, i+1),
			Reading: scoring.Reading{
				Dimension:  r.Dimension,
				Axis:       scoring.Capacity,
				Provenance: scoring.Battery,
				Value:      r.Normalized,
				RecordedAt: at,
			},
		})
	}
	return a, readings
}
