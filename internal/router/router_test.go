// SPDX-License-Identifier: Apache-2.0

package router

import (
	"errors"
	"math"
	"math/rand"
	"testing"
)

func testCandidates() []Candidate {
	return []Candidate{
		{ID: "a", Provider: "anthropic", Model: "m-a", InputPricePerMTok: 3, OutputPricePerMTok: 15},
		{ID: "b", Provider: "openai", Model: "m-b", InputPricePerMTok: 1, OutputPricePerMTok: 2},
		{ID: "c", Provider: "openrouter", Model: "m-c", InputPricePerMTok: 5, OutputPricePerMTok: 10},
	}
}

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name    string
		cands   []Candidate
		wantErr error
	}{
		{
			name:    "empty",
			cands:   nil,
			wantErr: ErrNoCandidates,
		},
		{
			name:    "empty id",
			cands:   []Candidate{{ID: ""}},
			wantErr: ErrEmptyID,
		},
		{
			name:    "duplicate id",
			cands:   []Candidate{{ID: "x"}, {ID: "x"}},
			wantErr: ErrDuplicateID,
		},
		{
			name:    "ok",
			cands:   testCandidates(),
			wantErr: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := New(tt.cands)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("New err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && r == nil {
				t.Fatal("New returned nil router with nil error")
			}
		})
	}
}

func TestRecordUnknownID(t *testing.T) {
	r, err := New(testCandidates())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Record("nope", Outcome{Success: true}); !errors.Is(err, ErrUnknownID) {
		t.Fatalf("Record unknown id err = %v, want ErrUnknownID", err)
	}
}

func TestRecordUpdatesRunningMean(t *testing.T) {
	// Custom reward = the arm's Success mapped to a fixed value we control via
	// Latency, so we can check the incremental mean exactly.
	rewards := []float64{1.0, 0.0, 0.5, 0.5}
	i := 0
	r, err := New(testCandidates(), WithRewardFunc(func(Outcome, Candidate) float64 {
		v := rewards[i]
		i++
		return v
	}))
	if err != nil {
		t.Fatal(err)
	}
	for range rewards {
		if err := r.Record("a", Outcome{}); err != nil {
			t.Fatal(err)
		}
	}
	stats := statByID(r.Stats())
	got := stats["a"]
	if got.Pulls != 4 {
		t.Fatalf("pulls = %d, want 4", got.Pulls)
	}
	want := (1.0 + 0.0 + 0.5 + 0.5) / 4
	if math.Abs(got.MeanReward-want) > 1e-9 {
		t.Fatalf("mean = %v, want %v", got.MeanReward, want)
	}
}

func TestSelectTriesEveryArmBeforeRepeating(t *testing.T) {
	r, err := New(testCandidates(), WithRand(rand.New(rand.NewSource(1))))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		c := r.Select()
		if seen[c.ID] {
			t.Fatalf("arm %q selected twice before all arms tried", c.ID)
		}
		seen[c.ID] = true
		if err := r.Record(c.ID, Outcome{Success: true}); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("saw %d distinct arms, want 3", len(seen))
	}
}

// TestUCB1ConvergesToBestArm drives the bandit against a fixed reward
// distribution and checks it plays the best arm the large majority of the time.
func TestUCB1ConvergesToBestArm(t *testing.T) {
	// Bernoulli success probabilities per arm; "b" is clearly best. Use free
	// candidates (no cost) so reward == success indicator.
	probs := map[string]float64{"a": 0.3, "b": 0.9, "c": 0.5}
	cands := []Candidate{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	env := rand.New(rand.NewSource(42))
	r, err := New(cands, WithRand(rand.New(rand.NewSource(7))))
	if err != nil {
		t.Fatal(err)
	}
	const n = 5000
	counts := map[string]int{}
	for i := 0; i < n; i++ {
		c := r.Select()
		success := env.Float64() < probs[c.ID]
		if err := r.Record(c.ID, Outcome{Success: success}); err != nil {
			t.Fatal(err)
		}
		counts[c.ID]++
	}
	if counts["b"] < counts["a"] || counts["b"] < counts["c"] {
		t.Fatalf("best arm not played most: %v", counts)
	}
	// UCB1 keeps exploring but should heavily favour the best arm.
	if frac := float64(counts["b"]) / n; frac < 0.75 {
		t.Fatalf("best arm fraction = %.3f, want >= 0.75 (counts %v)", frac, counts)
	}
	// Learned means should recover the true probabilities within a tolerance.
	for _, s := range r.Stats() {
		if math.Abs(s.MeanReward-probs[s.ID]) > 0.15 {
			t.Errorf("arm %q mean = %.3f, want ~%.3f", s.ID, s.MeanReward, probs[s.ID])
		}
	}
}

func TestEpsilonGreedyConvergesToBestArm(t *testing.T) {
	probs := map[string]float64{"a": 0.2, "b": 0.8}
	cands := []Candidate{{ID: "a"}, {ID: "b"}}
	env := rand.New(rand.NewSource(99))
	r, err := New(cands,
		WithEpsilonGreedy(0.1),
		WithRand(rand.New(rand.NewSource(3))),
	)
	if err != nil {
		t.Fatal(err)
	}
	const n = 4000
	counts := map[string]int{}
	for i := 0; i < n; i++ {
		c := r.Select()
		if err := r.Record(c.ID, Outcome{Success: env.Float64() < probs[c.ID]}); err != nil {
			t.Fatal(err)
		}
		counts[c.ID]++
	}
	if counts["b"] <= counts["a"] {
		t.Fatalf("epsilon-greedy did not favour best arm: %v", counts)
	}
}

func statByID(stats []ArmStat) map[string]ArmStat {
	m := make(map[string]ArmStat, len(stats))
	for _, s := range stats {
		m[s.ID] = s
	}
	return m
}
