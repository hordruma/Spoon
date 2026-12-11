// SPDX-License-Identifier: Apache-2.0

// Package eval is Spoon's SWE-bench-style evaluation harness
// (IMPLEMENTATION_PLAN §3.9, §16, and the roadmap "Eval" row: stand up a
// SWE-bench-style harness in CI by M2).
//
// A [Task] is a self-contained fixture: a set of workspace files, a natural-
// language prompt, and a [Check] predicate that decides pass/fail (borrowing
// SWE-bench's FAIL_TO_PASS gating idea — the check must go from failing to
// passing once the agent has done its work). A [Runner] materialises the task
// into a throwaway temp workspace, wires the real internal/engine loop over the
// real fs/shell/test tools, drives it with a [engine.Provider], and evaluates
// the check.
//
// The harness is provider-neutral on purpose: offline CI drives it with a
// [ScriptedProvider] (deterministic canned tool calls, no API key, no network),
// while a real eval swaps in an Anthropic/OpenAI provider behind the same
// interface. This keeps `go test ./internal/eval/...` hermetic while letting the
// exact same fixtures run against a live model when a key is present.
package eval

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/session"
	fstool "github.com/hordruma/spoon/internal/tools/fs"
	searchtool "github.com/hordruma/spoon/internal/tools/search"
	shelltool "github.com/hordruma/spoon/internal/tools/shell"
	testtool "github.com/hordruma/spoon/internal/tools/test"
)

// defaultSystem is the system prompt used for eval runs. It mirrors the CLI's
// framing so a fixture exercises the agent the way a real run would.
const defaultSystem = "You are Spoon, a coding agent. Work only through the provided tools, " +
	"preserve unrelated user changes, and report failures plainly."

// CheckResult is the verdict a [Check] returns for one task run.
type CheckResult struct {
	// Passed is the pass/fail decision.
	Passed bool
	// Detail explains the verdict (what was expected, what was found). It is
	// surfaced in the [Result] so a failing eval is diagnosable from the report
	// alone, not just a bare boolean.
	Detail string
}

// Check decides whether a task was solved by inspecting the post-run workspace.
// It is the SWE-bench-style gate: it must fail on the unmodified fixture and pass
// only once the agent has done the work. A Check must be read-only with respect
// to the task outcome (it may run commands, but must not itself perform the fix).
type Check func(ctx context.Context, workspace string) CheckResult

// Task is a single evaluation fixture.
type Task struct {
	// ID is a short stable identifier (used in reports and the temp-dir name).
	ID string
	// Prompt is the user instruction handed to the agent.
	Prompt string
	// Files is the initial workspace, as workspace-relative path -> content.
	// Parent directories are created as needed. An empty map is a bare workspace.
	Files map[string]string
	// Check decides pass/fail against the post-run workspace. A nil Check means
	// the task cannot pass (fail-loud: a fixture with no gate is a mistake).
	Check Check
}

// Scenario pairs a [Task] with the [engine.Provider] that drives it. Offline
// fixtures ship a [ScriptedProvider]; a live eval substitutes a real provider
// for the same Task. Provider is per-scenario because a ScriptedProvider is
// stateful (it advances through its canned responses).
type Scenario struct {
	Task     Task
	Provider engine.Provider
}

// Result is the outcome of running one [Task].
type Result struct {
	TaskID   string        `json:"task_id"`
	Passed   bool          `json:"passed"`
	Detail   string        `json:"detail,omitempty"`
	Error    string        `json:"error,omitempty"`
	Duration time.Duration `json:"duration_ns"`
}

// Report aggregates the results of a run.
type Report struct {
	GeneratedAt time.Time `json:"generated_at"`
	Total       int       `json:"total"`
	Passed      int       `json:"passed"`
	Failed      int       `json:"failed"`
	// Score is Passed/Total in [0,1]; 0 when there are no tasks.
	Score   float64  `json:"score"`
	Results []Result `json:"results"`
}

// Runner executes tasks. The zero value is usable; fields default when unset.
type Runner struct {
	// Model is the provider model identifier passed through to the engine. It is
	// ignored by the ScriptedProvider but honoured by real providers.
	Model string
	// MaxTokens caps model output per turn (0 => engine default).
	MaxTokens int
	// MaxSteps caps provider round-trips per task (0 => engine default).
	MaxSteps int
	// System overrides the system prompt (empty => defaultSystem).
	System string
}

// Run materialises task into a fresh temp workspace, drives the engine loop with
// provider over the real fs/shell/test tools, evaluates the task's Check, and
// returns a Result. The workspace is always removed before returning.
//
// A nil Check, an engine error, or a failing check all yield Passed=false. An
// engine error is recorded in Result.Error but the Check still runs so a partial
// solution is visible in the detail.
func (r *Runner) Run(ctx context.Context, task Task, provider engine.Provider) Result {
	start := time.Now()
	res := Result{TaskID: task.ID}

	ws, err := setupWorkspace(task)
	if err != nil {
		res.Error = err.Error()
		res.Duration = time.Since(start)
		return res
	}
	defer os.RemoveAll(ws)

	if err := r.runEngine(ctx, task, provider, ws); err != nil {
		res.Error = err.Error()
	}

	if task.Check == nil {
		res.Detail = "no Check defined: a fixture without a pass gate always fails"
		res.Duration = time.Since(start)
		return res
	}
	cr := task.Check(ctx, ws)
	res.Detail = cr.Detail
	// A task passes only when the loop completed cleanly AND the gate is green.
	res.Passed = res.Error == "" && cr.Passed
	res.Duration = time.Since(start)
	return res
}

// RunAll runs every scenario in order and returns an aggregate Report.
func (r *Runner) RunAll(ctx context.Context, scenarios []Scenario) Report {
	rep := Report{GeneratedAt: time.Now(), Results: make([]Result, 0, len(scenarios))}
	for _, s := range scenarios {
		rep.Results = append(rep.Results, r.Run(ctx, s.Task, s.Provider))
	}
	rep.finalize()
	return rep
}

// finalize computes the aggregate counters and score from Results.
func (rep *Report) finalize() {
	rep.Total = len(rep.Results)
	rep.Passed = 0
	for _, res := range rep.Results {
		if res.Passed {
			rep.Passed++
		}
	}
	rep.Failed = rep.Total - rep.Passed
	if rep.Total > 0 {
		rep.Score = float64(rep.Passed) / float64(rep.Total)
	}
}

// runEngine builds the registry + engine for one task and runs it to completion.
func (r *Runner) runEngine(ctx context.Context, task Task, provider engine.Provider, ws string) error {
	if provider == nil {
		return fmt.Errorf("eval: task %s has no provider", task.ID)
	}
	fs, err := fstool.New(ws)
	if err != nil {
		return fmt.Errorf("eval: fs tool: %w", err)
	}
	shell, err := shelltool.New(ws)
	if err != nil {
		return fmt.Errorf("eval: shell tool: %w", err)
	}
	tests, err := testtool.New(ws)
	if err != nil {
		return fmt.Errorf("eval: test tool: %w", err)
	}
	search, err := searchtool.New(ws)
	if err != nil {
		return fmt.Errorf("eval: search tool: %w", err)
	}
	reg := engine.NewRegistry()
	for _, tool := range []engine.Tool{fs, search, shell, tests} {
		if err := reg.RegisterTool(tool); err != nil {
			return fmt.Errorf("eval: register %s: %w", tool.Name(), err)
		}
	}

	bus := events.New(16)
	defer bus.Close()

	system := r.System
	if system == "" {
		system = defaultSystem
	}
	eng := engine.New(provider, reg, bus, engine.Options{
		Model:     r.Model,
		MaxTokens: r.MaxTokens,
		MaxSteps:  r.MaxSteps,
		// Auto-approve: eval runs are unattended. No profile adapters are
		// registered, so no confirmation gate fires in practice; this is a
		// defensive default so a future gating adapter can't silently hang CI.
		Confirm: func(context.Context, engine.ConfirmRequest) (bool, error) { return true, nil },
	})
	sess := &engine.Session{
		System:  system,
		History: []engine.Message{{Role: engine.RoleUser, Text: task.Prompt}},
		Ledger:  session.New("eval-"+task.ID, time.Now()),
	}
	return eng.Run(ctx, sess)
}

// setupWorkspace creates a temp dir, writes the task's files, and returns the
// symlink-resolved root (the fs/shell/test tools EvalSymlinks their root, and on
// some platforms the temp dir itself is under a symlink such as /tmp -> /private/tmp).
func setupWorkspace(task Task) (string, error) {
	base, err := os.MkdirTemp("", "spoon-eval-"+sanitizeID(task.ID)+"-")
	if err != nil {
		return "", fmt.Errorf("eval: create workspace: %w", err)
	}
	root, err := filepath.EvalSymlinks(base)
	if err != nil {
		os.RemoveAll(base)
		return "", fmt.Errorf("eval: resolve workspace: %w", err)
	}
	for rel, content := range task.Files {
		clean := filepath.Clean(rel)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			os.RemoveAll(root)
			return "", fmt.Errorf("eval: fixture file %q escapes the workspace", rel)
		}
		full := filepath.Join(root, clean)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			os.RemoveAll(root)
			return "", fmt.Errorf("eval: mkdir for %q: %w", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			os.RemoveAll(root)
			return "", fmt.Errorf("eval: write fixture %q: %w", rel, err)
		}
	}
	return root, nil
}

// sanitizeID makes a task ID safe for use in a temp-dir name.
func sanitizeID(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, id)
}
