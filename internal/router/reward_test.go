// SPDX-License-Identifier: Apache-2.0

package router

import (
	"math"
	"testing"
)

func TestCost(t *testing.T) {
	c := Candidate{InputPricePerMTok: 3, OutputPricePerMTok: 15}
	// 1M input @ $3 + 0.5M output @ $15 = 3 + 7.5 = 10.5
	got := Cost(c, Usage{InputTokens: 1_000_000, OutputTokens: 500_000})
	if math.Abs(got-10.5) > 1e-9 {
		t.Fatalf("Cost = %v, want 10.5", got)
	}
}

func TestDefaultRewardTradesCostVsSuccess(t *testing.T) {
	// Candidate priced so 1M output tokens = $1.00 exactly (== normalizer).
	c := Candidate{OutputPricePerMTok: 1.0}
	const w = 0.3
	const norm = 1.0

	tests := []struct {
		name    string
		outcome Outcome
		want    float64
	}{
		{
			name:    "failure is zero regardless of cost",
			outcome: Outcome{Success: false, Usage: Usage{OutputTokens: 10}},
			want:    0,
		},
		{
			name:    "free success is one",
			outcome: Outcome{Success: true},
			want:    1.0,
		},
		{
			name:    "half-normalizer success",
			outcome: Outcome{Success: true, Usage: Usage{OutputTokens: 500_000}}, // $0.50
			want:    1 - w*0.5,                                                   // 0.85
		},
		{
			name:    "at-normalizer success",
			outcome: Outcome{Success: true, Usage: Usage{OutputTokens: 1_000_000}}, // $1.00
			want:    1 - w*1.0,                                                     // 0.70
		},
		{
			name:    "cost above normalizer saturates",
			outcome: Outcome{Success: true, Usage: Usage{OutputTokens: 5_000_000}}, // $5.00
			want:    1 - w*1.0,                                                     // 0.70, clamped
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultReward(tt.outcome, c, w, norm)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("DefaultReward = %v, want %v", got, tt.want)
			}
		})
	}

	// Ordering guarantee: cheap success > expensive success > failure.
	cheap := DefaultReward(Outcome{Success: true, Usage: Usage{OutputTokens: 100_000}}, c, w, norm)
	pricey := DefaultReward(Outcome{Success: true, Usage: Usage{OutputTokens: 900_000}}, c, w, norm)
	fail := DefaultReward(Outcome{Success: false}, c, w, norm)
	if !(cheap > pricey && pricey > fail) {
		t.Fatalf("ordering violated: cheap=%v pricey=%v fail=%v", cheap, pricey, fail)
	}
}

func TestCostWeightZeroIgnoresCost(t *testing.T) {
	c := Candidate{OutputPricePerMTok: 100}
	got := DefaultReward(Outcome{Success: true, Usage: Usage{OutputTokens: 1_000_000}}, c, 0, 1)
	if got != 1.0 {
		t.Fatalf("with costWeight 0, reward = %v, want 1.0", got)
	}
}

func TestRewardClampedIntoUCBRange(t *testing.T) {
	// A custom reward returning out-of-range values must be clamped before it
	// pollutes the running mean.
	r, err := New([]Candidate{{ID: "x"}}, WithRewardFunc(func(Outcome, Candidate) float64 {
		return 42 // absurdly out of range
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Record("x", Outcome{}); err != nil {
		t.Fatal(err)
	}
	if m := r.Stats()[0].MeanReward; m != 1.0 {
		t.Fatalf("out-of-range reward not clamped: mean = %v, want 1.0", m)
	}
}
