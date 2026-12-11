// SPDX-License-Identifier: Apache-2.0

// Package session provides the state ledger — Spoon's in-process "blackboard"
// (IMPLEMENTATION_PLAN §3.1, §3.10). It is the shared, concurrency-safe state
// surface read and written by the agent loop, the adapters, and the background
// passive collectors, and (once orchestration lands) by parallel sub-agents.
//
// The ledger deliberately imports nothing from internal/engine: it holds
// primitive shared state (step counters, task metadata, provenance-tagged
// profile scores, adapter flags), not the conversation transcript. Keeping it
// engine-free is what lets engine depend on session without an import cycle.
package session

import (
	"sync"
	"time"
)

// Axis names the two axes every cognitive dimension is modelled on
// (IMPLEMENTATION_PLAN §0.2). Adapters fire off the Deployment axis; the
// Capacity axis governs how much chrome to remove / how far to get out of the way.
type Axis string

const (
	AxisCapacity   Axis = "capacity"
	AxisDeployment Axis = "deployment"
)

// Provenance tags where a dimension value came from, so a strong gamified-battery
// score can never suppress support that real-world signal says is needed
// (IMPLEMENTATION_PLAN §0.1). Precedence, highest first:
// clinical/override > passive+self-report (for executive constructs) > battery.
type Provenance string

const (
	ProvenanceClinical   Provenance = "clinical_report"
	ProvenanceOverride   Provenance = "manual_override"
	ProvenancePassive    Provenance = "passive_telemetry"
	ProvenanceSelfReport Provenance = "self_report"
	ProvenanceBattery    Provenance = "gamified_battery"
)

// Score is a single provenance-tagged reading on one axis of one dimension.
type Score struct {
	Value      float64
	Axis       Axis
	Provenance Provenance
	UpdatedAt  time.Time
}

// Ledger is the shared blackboard. All methods are safe for concurrent use.
type Ledger struct {
	mu sync.RWMutex

	taskID    string
	stepCount int
	startedAt time.Time

	// values holds arbitrary shared flags/state keyed by string. Typed profile
	// scores get their own map so adapters can query them without type asserting.
	values map[string]any
	scores map[string]Score // key: "<dimension>/<axis>"
}

// New returns an empty ledger for a task. startedAt is stamped by the caller so
// the ledger stays free of an implicit clock dependency.
func New(taskID string, startedAt time.Time) *Ledger {
	return &Ledger{
		taskID:    taskID,
		startedAt: startedAt,
		values:    make(map[string]any),
		scores:    make(map[string]Score),
	}
}

// TaskID returns the identifier of the task this ledger tracks.
func (l *Ledger) TaskID() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.taskID
}

// Step returns the current step count.
func (l *Ledger) Step() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stepCount
}

// AdvanceStep increments and returns the new step count.
func (l *Ledger) AdvanceStep() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stepCount++
	return l.stepCount
}

// Set stores an arbitrary shared value.
func (l *Ledger) Set(key string, value any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.values[key] = value
}

// Get retrieves a shared value and whether it was present.
func (l *Ledger) Get(key string) (any, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	v, ok := l.values[key]
	return v, ok
}

// SetScore records a provenance-tagged score for a dimension on one axis.
func (l *Ledger) SetScore(dimension string, s Score) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.scores[dimension+"/"+string(s.Axis)] = s
}

// Score returns the recorded score for a dimension/axis and whether it exists.
func (l *Ledger) Score(dimension string, axis Axis) (Score, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	s, ok := l.scores[dimension+"/"+string(axis)]
	return s, ok
}
