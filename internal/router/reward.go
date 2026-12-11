// SPDX-License-Identifier: Apache-2.0

package router

import "time"

// Usage captures token accounting for one provider call. It mirrors
// engine.Usage; the router redeclares it so this package stays decoupled from the
// engine (a caller adapts engine.Usage into this type when building an Outcome).
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Outcome is the observed result of using a candidate for one call. It is the
// raw signal the router turns into a scalar reward.
type Outcome struct {
	// Success is whether the call produced a usable result. A failed call
	// (provider error, timeout, unusable output) yields zero reward — the
	// fail-loud contract (§0.8) forbids the loop from auto-re-selecting, so the
	// router simply learns the arm was unreliable.
	Success bool
	// Usage is the token accounting used, with the candidate's price profile, to
	// compute cost.
	Usage Usage
	// Latency is wall-clock time for the call. Recorded for introspection and
	// available to a custom reward function; the default reward does not use it.
	Latency time.Duration
}

// Cost returns the USD cost of the given usage under a candidate's price profile.
// Prices are per one million tokens.
func Cost(c Candidate, u Usage) float64 {
	const perM = 1_000_000.0
	return float64(u.InputTokens)/perM*c.InputPricePerMTok +
		float64(u.OutputTokens)/perM*c.OutputPricePerMTok
}

// DefaultReward is the router's transparent reward function. It trades success
// against cost:
//
//	reward = 0                                  if !Success
//	reward = 1 - costWeight * normalizedCost    if Success
//
// where normalizedCost = min(Cost / costNormUSD, 1) is in [0,1], costWeight in
// [0,1] scales how much cost matters (0 = ignore cost, reward is a pure success
// indicator), and costNormUSD is the spend that saturates the penalty. The result
// is in [1-costWeight, 1] for a success and 0 for a failure.
//
// Worked example (defaults costWeight=0.3, costNormUSD=$1.00):
//   - success, $0.00 spend  → 1 - 0.3*0    = 1.00
//   - success, $0.50 spend  → 1 - 0.3*0.5  = 0.85
//   - success, ≥$1.00 spend → 1 - 0.3*1    = 0.70
//   - failure (any spend)   → 0.00
//
// So a cheap success always beats an expensive success, and any success always
// beats a failure — the ordering the router is meant to learn.
func DefaultReward(o Outcome, c Candidate, costWeight, costNormUSD float64) float64 {
	if !o.Success {
		return 0
	}
	if costNormUSD <= 0 {
		return 1
	}
	normalizedCost := Cost(c, o.Usage) / costNormUSD
	if normalizedCost > 1 {
		normalizedCost = 1
	}
	if normalizedCost < 0 {
		normalizedCost = 0
	}
	return 1 - costWeight*normalizedCost
}
