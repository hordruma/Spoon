// SPDX-License-Identifier: Apache-2.0

// Package router is Spoon's personalised model router: a multi-armed bandit that
// chooses among model/provider candidates and learns which ones give the best
// success-vs-cost tradeoff for this user (IMPLEMENTATION_PLAN §3.6).
//
// # What this package is (and is not)
//
// The router picks WHICH candidate (a provider+model pairing) to use for the next
// call. It never calls a provider itself and imports no provider, UI, or storage
// package — the loop wires Select → provider call → Record around it. Persistence
// is a caller concern reached through the Store seam (see snapshot.go); this
// package deliberately does not import internal/profile/store.
//
// # Algorithm: UCB1 (default), with epsilon-greedy as an alternative
//
// The default strategy is UCB1 (Auer, Cesa-Bianchi & Fischer, 2002), matching the
// settled §3.6 decision. For each arm the router computes a score
//
//	score_i = mean_i + c * sqrt(ln(N) / n_i)
//
// where mean_i is the arm's running mean reward in [0,1], n_i its pull count, N
// the total pulls, and c the exploration constant (default 1.4 ≈ sqrt(2), the
// §3.6 `explore_init`). Select returns the arm with the highest score; any arm
// with zero pulls is a "must-try" and is chosen before any visited arm.
//
// Why UCB1 rather than epsilon-greedy as the default:
//   - Deterministic given state — no exploration coin-flip — so behaviour is easy
//     to reason about and audit, which matters for a user-facing router.
//   - The confidence term self-anneals: exploration shrinks as an arm accrues
//     pulls, so the router stops paying to re-learn what it already knows without
//     a hand-tuned decay schedule.
//   - Sub-linear regret bounds are well understood for stationary rewards.
//
// Tradeoffs: UCB1 assumes (roughly) stationary reward distributions and bounded
// rewards in [0,1] — both hold here because the reward function (reward.go) is
// clamped to [0,1]. If model quality/pricing drifts over long horizons a recency
// decay would help; that is left as a documented future extension rather than
// built speculatively. Epsilon-greedy is offered via WithEpsilonGreedy for
// callers who want cheap, tunable, non-annealing exploration.
//
// # Concurrency
//
// A Router may be shared across concurrent agents. All mutable state (arm
// estimates, total pulls, the RNG) is guarded by a single mutex, so Select,
// Record, Stats, Snapshot, and Restore are safe to call from multiple goroutines.
package router

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"time"
)

// Candidate describes one routable option: a provider+model pairing with a static
// cost profile. It is a plain value; the router copies it and never mutates it.
type Candidate struct {
	// ID uniquely identifies this candidate within a Router (the bandit "arm"
	// key). It is also the key used by Record and in Snapshot/Restore.
	ID string
	// Provider is the provider label (e.g. "anthropic", "openrouter"), matching
	// engine.Provider.Name(). Informational; the router routes on ID.
	Provider string
	// Model is the provider-specific model id (e.g. "claude-sonnet-4").
	Model string
	// InputPricePerMTok is the price in USD per one million input tokens.
	InputPricePerMTok float64
	// OutputPricePerMTok is the price in USD per one million output tokens.
	OutputPricePerMTok float64
}

// Strategy selects the bandit's exploration policy.
type Strategy int

const (
	// StrategyUCB1 is the deterministic upper-confidence-bound policy (default).
	StrategyUCB1 Strategy = iota
	// StrategyEpsilonGreedy explores uniformly at random with probability epsilon
	// and otherwise exploits the current best arm.
	StrategyEpsilonGreedy
)

// arm is the mutable per-candidate state. mean is the running (sample-average)
// mean reward; updating it incrementally is the mean form of Welford's algorithm
// and avoids storing every reward.
type arm struct {
	cand  Candidate
	pulls int
	mean  float64
}

// Router is a multi-armed bandit over a fixed set of candidates. Construct it
// with New; it is safe for concurrent use.
type Router struct {
	mu         sync.Mutex
	arms       []*arm
	byID       map[string]*arm
	totalPulls int

	// configuration (immutable after New)
	strategy     Strategy
	exploreConst float64
	epsilon      float64
	rewardFn     func(Outcome, Candidate) float64
	costWeight   float64
	costNormUSD  float64

	rng *rand.Rand
}

// Option configures a Router at construction.
type Option func(*Router)

// WithStrategy selects the exploration policy (default StrategyUCB1).
func WithStrategy(s Strategy) Option {
	return func(r *Router) { r.strategy = s }
}

// WithExplorationConstant sets the UCB1 exploration constant c (default 1.4). A
// larger c explores more aggressively. Ignored by epsilon-greedy.
func WithExplorationConstant(c float64) Option {
	return func(r *Router) { r.exploreConst = c }
}

// WithEpsilonGreedy switches to epsilon-greedy with the given exploration rate in
// [0,1] (0 = pure exploit, 1 = pure random).
func WithEpsilonGreedy(epsilon float64) Option {
	return func(r *Router) {
		r.strategy = StrategyEpsilonGreedy
		r.epsilon = epsilon
	}
}

// WithRand injects the RNG, making Select and epsilon-greedy exploration
// deterministic in tests. If unset, the router seeds from the wall clock.
func WithRand(rng *rand.Rand) Option {
	return func(r *Router) { r.rng = rng }
}

// WithCostWeight sets how strongly the default reward penalises cost, in [0,1]
// (default 0.3). See DefaultReward in reward.go. Ignored if WithRewardFunc is set.
func WithCostWeight(w float64) Option {
	return func(r *Router) { r.costWeight = w }
}

// WithCostNormalizer sets the USD cost that maps to a fully-saturated cost penalty
// in the default reward (default $1.00). Ignored if WithRewardFunc is set.
func WithCostNormalizer(usd float64) Option {
	return func(r *Router) { r.costNormUSD = usd }
}

// WithRewardFunc fully overrides the reward function. The returned value should be
// in [0,1] for UCB1's guarantees to hold; the router clamps it defensively.
func WithRewardFunc(fn func(Outcome, Candidate) float64) Option {
	return func(r *Router) { r.rewardFn = fn }
}

var (
	// ErrNoCandidates is returned by New when the candidate slice is empty.
	ErrNoCandidates = errors.New("router: at least one candidate is required")
	// ErrDuplicateID is returned by New when two candidates share an ID.
	ErrDuplicateID = errors.New("router: duplicate candidate id")
	// ErrEmptyID is returned by New when a candidate has an empty ID.
	ErrEmptyID = errors.New("router: candidate id must be non-empty")
	// ErrUnknownID is returned by Record/Restore for an id with no matching arm.
	ErrUnknownID = errors.New("router: unknown candidate id")
)

// Default configuration constants.
const (
	defaultExploreConst = 1.4  // §3.6 explore_init ≈ sqrt(2)
	defaultCostWeight   = 0.3  // §3.6 w_cost
	defaultCostNormUSD  = 1.00 // one dollar of spend saturates the cost penalty
)

// New builds a Router over the given candidates. It fails loudly on an empty
// candidate set, an empty id, or duplicate ids — the caller must fix the config
// rather than have the router silently drop or dedupe arms.
func New(candidates []Candidate, opts ...Option) (*Router, error) {
	if len(candidates) == 0 {
		return nil, ErrNoCandidates
	}
	r := &Router{
		byID:         make(map[string]*arm, len(candidates)),
		strategy:     StrategyUCB1,
		exploreConst: defaultExploreConst,
		costWeight:   defaultCostWeight,
		costNormUSD:  defaultCostNormUSD,
	}
	for _, c := range candidates {
		if c.ID == "" {
			return nil, ErrEmptyID
		}
		if _, dup := r.byID[c.ID]; dup {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateID, c.ID)
		}
		a := &arm{cand: c}
		r.arms = append(r.arms, a)
		r.byID[c.ID] = a
	}
	for _, opt := range opts {
		opt(r)
	}
	if r.rng == nil {
		r.rng = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	if r.costNormUSD <= 0 {
		// Guard against a divide-by-zero in the default reward; treat a
		// non-positive normalizer as "cost is irrelevant".
		r.costNormUSD = defaultCostNormUSD
	}
	return r, nil
}

// Select returns the candidate the bandit chooses next. It does not mutate the
// arm estimates; the caller must feed the result back via Record once the
// outcome is known. Safe for concurrent use.
func (r *Router) Select() Candidate {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.strategy {
	case StrategyEpsilonGreedy:
		return r.selectEpsilonGreedy().cand
	default:
		return r.selectUCB1().cand
	}
}

// selectUCB1 assumes r.mu is held. Unvisited arms are must-tries; among visited
// arms the highest UCB score wins, with ties broken uniformly at random.
func (r *Router) selectUCB1() *arm {
	if a := r.randomUnvisited(); a != nil {
		return a
	}
	total := float64(r.totalPulls)
	best := r.arms[0]
	bestScore := math.Inf(-1)
	ties := 0
	for _, a := range r.arms {
		score := a.mean + r.exploreConst*math.Sqrt(math.Log(total)/float64(a.pulls))
		switch {
		case score > bestScore:
			best, bestScore, ties = a, score, 1
		case score == bestScore:
			// Reservoir tie-break so all equal-score arms are equally likely.
			ties++
			if r.rng.Intn(ties) == 0 {
				best = a
			}
		}
	}
	return best
}

// selectEpsilonGreedy assumes r.mu is held.
func (r *Router) selectEpsilonGreedy() *arm {
	if a := r.randomUnvisited(); a != nil {
		return a
	}
	if r.rng.Float64() < r.epsilon {
		return r.arms[r.rng.Intn(len(r.arms))]
	}
	best := r.arms[0]
	ties := 0
	for _, a := range r.arms {
		switch {
		case a.mean > best.mean:
			best, ties = a, 1
		case a.mean == best.mean:
			ties++
			if r.rng.Intn(ties) == 0 {
				best = a
			}
		}
	}
	return best
}

// randomUnvisited returns a uniformly random arm with zero pulls, or nil if every
// arm has been pulled. Assumes r.mu is held.
func (r *Router) randomUnvisited() *arm {
	var pick *arm
	seen := 0
	for _, a := range r.arms {
		if a.pulls == 0 {
			seen++
			if r.rng.Intn(seen) == 0 {
				pick = a
			}
		}
	}
	return pick
}

// Record folds an outcome into the arm identified by candidateID, updating its
// pull count and running mean reward. It fails loudly on an unknown id rather
// than silently discarding the signal. Safe for concurrent use.
func (r *Router) Record(candidateID string, outcome Outcome) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.byID[candidateID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownID, candidateID)
	}
	reward := clamp01(r.reward(outcome, a.cand))
	a.pulls++
	a.mean += (reward - a.mean) / float64(a.pulls)
	r.totalPulls++
	return nil
}

// reward computes the reward for an outcome, using the injected reward function
// if set or DefaultReward otherwise. Assumes r.mu is held.
func (r *Router) reward(o Outcome, c Candidate) float64 {
	if r.rewardFn != nil {
		return r.rewardFn(o, c)
	}
	return DefaultReward(o, c, r.costWeight, r.costNormUSD)
}

// ArmStat is a read-only snapshot of one arm's learned state, for `spoon stats`
// and router introspection.
type ArmStat struct {
	ID         string
	Provider   string
	Model      string
	Pulls      int
	MeanReward float64
}

// Stats returns a per-arm view in candidate order. Safe for concurrent use.
func (r *Router) Stats() []ArmStat {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ArmStat, len(r.arms))
	for i, a := range r.arms {
		out[i] = ArmStat{
			ID:         a.cand.ID,
			Provider:   a.cand.Provider,
			Model:      a.cand.Model,
			Pulls:      a.pulls,
			MeanReward: a.mean,
		}
	}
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
