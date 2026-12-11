// SPDX-License-Identifier: Apache-2.0

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Blackboard is the shared, concurrency-safe workspace sub-agents coordinate
// through (IMPLEMENTATION_PLAN §0.7: local in-process shared memory, not a
// distributed queue). Agents post findings and read/write shared keys; the
// orchestrator and a synthesis step read the accumulated state afterwards.
type Blackboard struct {
	mu       sync.RWMutex
	findings []Finding
	kv       map[string]string
}

// Finding is one note an agent posts to the shared blackboard.
type Finding struct {
	AgentID string `json:"agentId"`
	Note    string `json:"note"`
}

// NewBlackboard returns an empty blackboard ready for concurrent use.
func NewBlackboard() *Blackboard {
	return &Blackboard{kv: map[string]string{}}
}

// Post appends a finding. Safe for concurrent callers.
func (b *Blackboard) Post(agentID, note string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.findings = append(b.findings, Finding{AgentID: agentID, Note: note})
}

// Findings returns a copy of all posted findings in insertion order.
func (b *Blackboard) Findings() []Finding {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]Finding(nil), b.findings...)
}

// Set stores a shared key/value.
func (b *Blackboard) Set(key, value string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.kv[key] = value
}

// Get reads a shared key.
func (b *Blackboard) Get(key string) (string, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	v, ok := b.kv[key]
	return v, ok
}

// AgentSpec is one sub-agent's assignment within a swarm.
type AgentSpec struct {
	ID   string
	Role string
	Task string
}

// AgentResult is a sub-agent's outcome. Err is the fail-loud error that ended
// the agent, if any; a failed agent does not cancel its siblings, but the swarm
// surfaces the failure to the caller.
type AgentResult struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Summary string `json:"summary"`
	Err     error  `json:"-"`
	Failed  bool   `json:"failed"`
}

// AgentRunner runs one sub-agent to completion. Real runners build an engine
// loop over a workspace; tests inject fakes. It may Post to the blackboard.
type AgentRunner func(ctx context.Context, spec AgentSpec, bb *Blackboard) (AgentResult, error)

// Synthesizer folds the completed results and the shared blackboard into a final
// summary. It is optional; when nil the report carries an empty synthesis.
type Synthesizer func(ctx context.Context, results []AgentResult, bb *Blackboard) (string, error)

// SwarmReport is the outcome of a swarm run.
type SwarmReport struct {
	Results   []AgentResult `json:"results"`
	Findings  []Finding     `json:"findings"`
	Synthesis string        `json:"synthesis"`
}

// SwarmOptions configure a swarm run.
type SwarmOptions struct {
	// Concurrency bounds how many sub-agents run at once (default: len(specs),
	// i.e. all in parallel). Values <1 mean unbounded/all.
	Concurrency int
	Synthesize  Synthesizer
	Blackboard  *Blackboard
}

// RunSwarm fans specs out through run with bounded concurrency, collects every
// result (a failing agent drops to Failed rather than cancelling its siblings),
// then optionally synthesizes. It returns the report and, if any agent failed,
// a joined error so the failure is never silent (fail-loud, §0.8).
func RunSwarm(ctx context.Context, specs []AgentSpec, run AgentRunner, opts SwarmOptions) (SwarmReport, error) {
	if run == nil {
		return SwarmReport{}, errors.New("orchestrator: nil agent runner")
	}
	bb := opts.Blackboard
	if bb == nil {
		bb = NewBlackboard()
	}
	limit := opts.Concurrency
	if limit < 1 || limit > len(specs) {
		limit = len(specs)
	}

	results := make([]AgentResult, len(specs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, max(1, limit))
	for i := range specs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			spec := specs[i]
			if err := ctx.Err(); err != nil {
				results[i] = AgentResult{ID: spec.ID, Role: spec.Role, Err: err, Failed: true}
				return
			}
			res, err := run(ctx, spec, bb)
			res.ID, res.Role = spec.ID, spec.Role
			if err != nil {
				res.Err, res.Failed = err, true
			}
			results[i] = res
		}(i)
	}
	wg.Wait()

	report := SwarmReport{Results: results, Findings: bb.Findings()}
	var errs []error
	for _, r := range results {
		if r.Failed {
			e := r.Err
			if e == nil {
				e = fmt.Errorf("agent %s failed", r.ID)
			}
			errs = append(errs, fmt.Errorf("agent %s: %w", r.ID, e))
		}
	}
	if opts.Synthesize != nil && len(errs) == 0 {
		synth, err := opts.Synthesize(ctx, results, bb)
		if err != nil {
			return report, fmt.Errorf("orchestrator: synthesis: %w", err)
		}
		report.Synthesis = synth
	}
	if len(errs) > 0 {
		return report, errors.Join(errs...)
	}
	return report, nil
}

// FanOutTasks builds one AgentSpec per task string with stable ids/roles. It is
// the simple decomposition the CLI uses when explicit subtasks are supplied.
func FanOutTasks(tasks []string, role string) []AgentSpec {
	specs := make([]AgentSpec, 0, len(tasks))
	for i, task := range tasks {
		specs = append(specs, AgentSpec{ID: fmt.Sprintf("agent-%d", i+1), Role: role, Task: task})
	}
	return specs
}

// SummariesByAgent returns each agent's summary keyed by id, sorted for stable
// output.
func SummariesByAgent(results []AgentResult) []AgentResult {
	out := append([]AgentResult(nil), results...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
