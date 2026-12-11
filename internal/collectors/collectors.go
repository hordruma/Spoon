// SPDX-License-Identifier: Apache-2.0

// Package collectors turns observed behavior into passive-telemetry readings
// (IMPLEMENTATION_PLAN M6). The signals come from the user's real coding
// sessions (connector hook events) and Spoon's own intervention log, not from a
// clinician or a gamified test.
//
// These are behavioral PROXIES, not diagnoses. Per the settled provenance rule
// (§0.1), passive telemetry outranks the gamified battery for executive /
// deployment constructs — real-world signal beats a quiet-room test — while
// clinical reports and manual overrides still outrank passive telemetry. Every
// reading here is therefore on the Deployment axis with Provenance = passive.
//
// Each proxy is emitted only when it has at least MinSamples of evidence; below
// that it is skipped rather than guessed, so a thin log never fabricates a
// confident signal.
package collectors

import (
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

// MinSamples is the minimum evidence a proxy needs before it emits a reading.
const MinSamples = 10

// minOverridePairs is the minimum cooldown/decision pairs the impulsivity proxy
// needs (it is scarcer than raw events, so its floor is lower).
const minOverridePairs = 5

// PassiveReadings derives deployment-axis passive readings from behavior. It is
// pure over its inputs so it can be unit-tested without a store.
func PassiveReadings(events []store.EventRecord, interventions []store.Intervention, at time.Time) []scoring.Reading {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var out []scoring.Reading
	if r, ok := taskMonitoringFromErrors(events, at); ok {
		out = append(out, r)
	}
	if r, ok := attentionFromSwitches(events, at); ok {
		out = append(out, r)
	}
	if r, ok := impulsivityFromOverrides(interventions, at); ok {
		out = append(out, r)
	}
	return out
}

// taskMonitoringFromErrors proxies error-monitoring by the failure rate of the
// user's executed commands: work that ships with a high error rate is a sign of
// weaker real-world error catching. spared = 1 - failureRate.
func taskMonitoringFromErrors(events []store.EventRecord, at time.Time) (scoring.Reading, bool) {
	total, failed := 0, 0
	for _, e := range events {
		code, ok := exitCode(e.Data)
		if !ok {
			continue
		}
		total++
		if code != 0 {
			failed++
		}
	}
	if total < MinSamples {
		return scoring.Reading{}, false
	}
	spared := 1 - float64(failed)/float64(total)
	return deploymentReading("task_monitoring", spared, at), true
}

// attentionFromSwitches proxies sustained attention by how often the user hops
// between projects: frequent context switching is a real-world attention signal.
// spared = 1 - switchRate.
func attentionFromSwitches(events []store.EventRecord, at time.Time) (scoring.Reading, bool) {
	seq := make([]store.EventRecord, 0, len(events))
	for _, e := range events {
		if projectID(e.Data) != "" {
			seq = append(seq, e)
		}
	}
	if len(seq) < MinSamples {
		return scoring.Reading{}, false
	}
	sort.Slice(seq, func(i, j int) bool {
		if !seq[i].OccurredAt.Equal(seq[j].OccurredAt) {
			return seq[i].OccurredAt.Before(seq[j].OccurredAt)
		}
		return seq[i].ID < seq[j].ID
	})
	switches := 0
	for i := 1; i < len(seq); i++ {
		if projectID(seq[i].Data) != projectID(seq[i-1].Data) {
			switches++
		}
	}
	switchRate := float64(switches) / float64(len(seq)-1)
	return deploymentReading("attention", 1-clamp01(switchRate), at), true
}

// impulsivityFromOverrides proxies inhibition by how often a destructive-action
// cooldown was proceeded through (override) versus stopped (honored). A high
// override rate — acting despite the pause — is a sign of weaker inhibition.
// It only measures users who already receive the cooldown, so it is scaffolding
// that refines an existing estimate rather than establishing one from scratch.
func impulsivityFromOverrides(interventions []store.Intervention, at time.Time) (scoring.Reading, bool) {
	bySession := map[string][]store.Intervention{}
	for _, it := range interventions {
		bySession[it.SessionID] = append(bySession[it.SessionID], it)
	}
	overrides, honored := 0, 0
	for _, seq := range bySession {
		sort.Slice(seq, func(i, j int) bool { return seq[i].ID < seq[j].ID })
		awaiting := false
		for _, it := range seq {
			if it.Kind == store.InterventionKind && it.Label == "impulsivity-guard" {
				awaiting = true
				continue
			}
			if it.Kind == store.OutcomeKind && awaiting {
				switch it.Label {
				case "approved":
					overrides++
					awaiting = false
				case "declined":
					honored++
					awaiting = false
				}
			}
		}
	}
	pairs := overrides + honored
	if pairs < minOverridePairs {
		return scoring.Reading{}, false
	}
	spared := 1 - float64(overrides)/float64(pairs)
	return deploymentReading("inhibition", spared, at), true
}

func deploymentReading(dimension string, spared float64, at time.Time) scoring.Reading {
	return scoring.Reading{
		Dimension:  dimension,
		Axis:       scoring.Deployment,
		Provenance: scoring.Passive,
		Value:      clamp01(spared),
		RecordedAt: at,
	}
}

// exitCode extracts a numeric exit code from event data, tolerating the several
// shapes a connector may have stored (int, float, json.Number, string).
func exitCode(data map[string]any) (int, bool) {
	v, ok := data["exitCode"]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case string:
		if i, err := strconv.Atoi(n); err == nil {
			return i, true
		}
	}
	return 0, false
}

func projectID(data map[string]any) string {
	if v, ok := data["projectId"].(string); ok {
		return v
	}
	return ""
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
