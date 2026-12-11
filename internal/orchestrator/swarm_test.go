// SPDX-License-Identifier: Apache-2.0

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRunSwarmFansOutAndSynthesizes(t *testing.T) {
	specs := FanOutTasks([]string{"a", "b", "c"}, "worker")
	run := func(_ context.Context, spec AgentSpec, bb *Blackboard) (AgentResult, error) {
		bb.Post(spec.ID, "did "+spec.Task)
		return AgentResult{Summary: "done " + spec.Task}, nil
	}
	synth := func(_ context.Context, results []AgentResult, bb *Blackboard) (string, error) {
		return fmt.Sprintf("%d agents, %d findings", len(results), len(bb.Findings())), nil
	}
	rep, err := RunSwarm(context.Background(), specs, run, SwarmOptions{Synthesize: synth})
	if err != nil {
		t.Fatalf("RunSwarm: %v", err)
	}
	if len(rep.Results) != 3 || len(rep.Findings) != 3 {
		t.Fatalf("results=%d findings=%d", len(rep.Results), len(rep.Findings))
	}
	if rep.Synthesis != "3 agents, 3 findings" {
		t.Fatalf("synthesis = %q", rep.Synthesis)
	}
}

func TestRunSwarmSurfacesFailuresWithoutCancellingSiblings(t *testing.T) {
	specs := FanOutTasks([]string{"ok1", "boom", "ok2"}, "worker")
	var completed int32
	run := func(_ context.Context, spec AgentSpec, _ *Blackboard) (AgentResult, error) {
		atomic.AddInt32(&completed, 1)
		if spec.Task == "boom" {
			return AgentResult{}, errors.New("kaboom")
		}
		return AgentResult{Summary: "ok"}, nil
	}
	// Synthesis must be skipped when any agent failed.
	synthCalled := false
	rep, err := RunSwarm(context.Background(), specs, run, SwarmOptions{
		Synthesize: func(context.Context, []AgentResult, *Blackboard) (string, error) { synthCalled = true; return "x", nil },
	})
	if err == nil {
		t.Fatal("expected a joined failure error")
	}
	if atomic.LoadInt32(&completed) != 3 {
		t.Fatalf("all siblings must still run, completed=%d", completed)
	}
	failed := 0
	for _, r := range rep.Results {
		if r.Failed {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("want exactly 1 failed agent, got %d", failed)
	}
	if synthCalled {
		t.Fatal("synthesis must be skipped on failure")
	}
}

func TestRunSwarmRespectsConcurrencyBound(t *testing.T) {
	const n = 20
	specs := make([]AgentSpec, n)
	for i := range specs {
		specs[i] = AgentSpec{ID: fmt.Sprintf("a%d", i), Task: "t"}
	}
	var mu sync.Mutex
	var inFlight, peak int
	run := func(_ context.Context, _ AgentSpec, _ *Blackboard) (AgentResult, error) {
		mu.Lock()
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		mu.Unlock()
		// brief spin so overlap is real
		for i := 0; i < 1000; i++ {
			_ = i
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
		return AgentResult{}, nil
	}
	if _, err := RunSwarm(context.Background(), specs, run, SwarmOptions{Concurrency: 4}); err != nil {
		t.Fatal(err)
	}
	if peak > 4 {
		t.Fatalf("concurrency bound violated: peak=%d > 4", peak)
	}
}

func TestBlackboardConcurrentSafe(t *testing.T) {
	bb := NewBlackboard()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			bb.Post(fmt.Sprintf("a%d", i), "note")
			bb.Set(fmt.Sprintf("k%d", i), "v")
			_, _ = bb.Get("k0")
			_ = bb.Findings()
		}(i)
	}
	wg.Wait()
	if len(bb.Findings()) != 50 {
		t.Fatalf("want 50 findings, got %d", len(bb.Findings()))
	}
}
