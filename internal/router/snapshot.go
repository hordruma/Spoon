// SPDX-License-Identifier: Apache-2.0

package router

import "fmt"

// ArmState is the persistable learned state of a single arm. It is a plain value
// so a caller can serialise it (JSON, the routing_policy table, etc.) without
// this package knowing the storage format.
type ArmState struct {
	ID    string  `json:"id"`
	Pulls int     `json:"pulls"`
	Mean  float64 `json:"mean"`
}

// Snapshot is the full learned state of a Router: enough to resume the bandit in
// a later run. Candidate definitions (ids, models, prices) are NOT stored here —
// they come from configuration and are re-supplied to New; Snapshot carries only
// what was learned.
type Snapshot struct {
	Arms       []ArmState `json:"arms"`
	TotalPulls int        `json:"total_pulls"`
}

// Store is the persistence seam. A caller implements it against whatever backing
// store it likes (a file, internal/profile/store's routing_policy table, ...);
// this package neither imports nor assumes any of them. Both methods may fail
// loudly — the router does not swallow storage errors.
type Store interface {
	// Load returns the previously saved snapshot. A nil snapshot with a nil error
	// means "no prior state" (cold start).
	Load() (*Snapshot, error)
	// Save persists the snapshot.
	Save(*Snapshot) error
}

// Snapshot returns a copy of the router's current learned state. Safe for
// concurrent use.
func (r *Router) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	arms := make([]ArmState, len(r.arms))
	for i, a := range r.arms {
		arms[i] = ArmState{ID: a.cand.ID, Pulls: a.pulls, Mean: a.mean}
	}
	return Snapshot{Arms: arms, TotalPulls: arms2total(arms)}
}

// arms2total recomputes the total from per-arm pulls so a Snapshot is internally
// consistent even if the caller mutated one field.
func arms2total(arms []ArmState) int {
	total := 0
	for _, a := range arms {
		total += a.Pulls
	}
	return total
}

// Restore loads learned state into the router, matching arm states to candidates
// by id. It fails loudly if a snapshot references an id the router has no arm for
// — a stale or mismatched snapshot must surface, not be silently ignored.
// Candidates present in the router but absent from the snapshot keep their
// current (typically zero) state, so adding a new candidate across runs is safe.
// Restore replaces state; it does not merge counts.
func (r *Router) Restore(s Snapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Validate before mutating so a bad snapshot leaves the router untouched.
	for _, as := range s.Arms {
		if _, ok := r.byID[as.ID]; !ok {
			return fmt.Errorf("%w: %q", ErrUnknownID, as.ID)
		}
	}
	// Reset then apply, so ids missing from the snapshot are zeroed.
	for _, a := range r.arms {
		a.pulls = 0
		a.mean = 0
	}
	total := 0
	for _, as := range s.Arms {
		a := r.byID[as.ID]
		a.pulls = as.Pulls
		a.mean = as.Mean
		total += as.Pulls
	}
	r.totalPulls = total
	return nil
}
