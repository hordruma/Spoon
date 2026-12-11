// SPDX-License-Identifier: Apache-2.0

package router

import (
	"math/rand"
	"sync"
	"testing"
)

// TestConcurrentSelectRecord hammers the router from many goroutines. Run with
// `go test -race` to verify the mutex fully guards mutable state (arms, total
// pulls, the RNG).
func TestConcurrentSelectRecord(t *testing.T) {
	r, err := New(testCandidates(), WithRand(rand.New(rand.NewSource(11))))
	if err != nil {
		t.Fatal(err)
	}
	const goroutines = 16
	const perG = 500
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				c := r.Select()
				if err := r.Record(c.ID, Outcome{Success: i%2 == 0, Usage: Usage{OutputTokens: 100}}); err != nil {
					t.Errorf("Record: %v", err)
					return
				}
				_ = r.Stats()
				_ = r.Snapshot()
			}
		}()
	}
	wg.Wait()

	total := 0
	for _, s := range r.Stats() {
		total += s.Pulls
	}
	if want := goroutines * perG; total != want {
		t.Fatalf("total pulls = %d, want %d", total, want)
	}
}
