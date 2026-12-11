// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

// The offline fixtures must all pass deterministically with the scripted
// provider — this is the gate CI relies on. If go is unavailable the fix-go-test
// fixture can't run its check, so that case is skipped rather than failed.
func TestOfflineScenariosPass(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH; skipping fixtures that shell out to go test")
	}
	r := &Runner{}
	rep := r.RunAll(context.Background(), OfflineScenarios())

	if rep.Total != 2 {
		t.Fatalf("want 2 tasks, got %d", rep.Total)
	}
	for _, res := range rep.Results {
		if !res.Passed {
			t.Errorf("fixture %s did not pass: error=%q detail=%q", res.TaskID, res.Error, res.Detail)
		}
	}
	if rep.Passed != rep.Total || rep.Score != 1.0 {
		t.Fatalf("want a perfect score, got passed=%d/%d score=%.2f", rep.Passed, rep.Total, rep.Score)
	}
}

// A single create-file fixture passes without needing the go toolchain.
func TestCreateFileFixture(t *testing.T) {
	s := createFileScenario()
	res := (&Runner{}).Run(context.Background(), s.Task, s.Provider)
	if !res.Passed {
		t.Fatalf("create-file fixture failed: error=%q detail=%q", res.Error, res.Detail)
	}
}

// The Check is a genuine gate: an unsolved task (a provider that never touches
// the workspace) must fail, and the temp workspace must be cleaned up.
func TestCheckFailsOnUnsolvedTask(t *testing.T) {
	task := Task{
		ID:     "unsolved",
		Prompt: "do nothing",
		Files:  map[string]string{},
		Check:  FileExists("SHOULD_NOT_EXIST.txt"),
	}
	// Provider immediately ends the turn without doing any work.
	res := (&Runner{}).Run(context.Background(), task, NewScriptedProvider(EndTurnStep("done")))
	if res.Passed {
		t.Fatal("expected unsolved task to fail its check")
	}
}

// A nil Check can never pass (fail-loud: a fixture without a gate is a mistake).
func TestNilCheckNeverPasses(t *testing.T) {
	task := Task{ID: "no-gate", Prompt: "x", Check: nil}
	res := (&Runner{}).Run(context.Background(), task, NewScriptedProvider(EndTurnStep("done")))
	if res.Passed {
		t.Fatal("a task with no Check must not pass")
	}
}

// An engine error (here: the script runs dry mid-turn) fails the task and is
// recorded, not swallowed.
func TestEngineErrorFailsLoud(t *testing.T) {
	task := Task{
		ID:     "runs-dry",
		Prompt: "write a file",
		Files:  map[string]string{},
		Check:  FileExists("anything.txt"),
	}
	// The provider asks for a tool call but has no follow-up response, so the loop
	// runs out of scripted turns after feeding the tool result back.
	prov := NewScriptedProvider(
		ToolCallStep("c1", "fs", map[string]any{"op": "write", "path": "anything.txt", "content": "x"}),
	)
	res := (&Runner{}).Run(context.Background(), task, prov)
	if res.Passed {
		t.Fatal("a task whose loop errored must not pass")
	}
	if res.Error == "" {
		t.Fatal("expected the engine error to be recorded on the result")
	}
}

// Report serialises to JSON with the aggregate fields populated.
func TestReportJSON(t *testing.T) {
	rep := Report{Results: []Result{
		{TaskID: "a", Passed: true},
		{TaskID: "b", Passed: false, Detail: "nope"},
	}}
	rep.finalize()
	if rep.Total != 2 || rep.Passed != 1 || rep.Failed != 1 || rep.Score != 0.5 {
		t.Fatalf("bad aggregate: %+v", rep)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		t.Fatalf("encode report: %v", err)
	}
	var round Report
	if err := json.Unmarshal(buf.Bytes(), &round); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if round.Score != 0.5 || len(round.Results) != 2 {
		t.Fatalf("round-trip mismatch: %+v", round)
	}
}

// setupWorkspace refuses a fixture path that escapes the workspace.
func TestSetupWorkspaceRejectsEscape(t *testing.T) {
	_, err := setupWorkspace(Task{ID: "evil", Files: map[string]string{"../escape.txt": "x"}})
	if err == nil {
		t.Fatal("expected an escaping fixture path to be rejected")
	}
}

// setupWorkspace writes nested files and the dir is removable afterwards.
func TestSetupWorkspaceNested(t *testing.T) {
	ws, err := setupWorkspace(Task{ID: "nested", Files: map[string]string{"a/b/c.txt": "hi"}})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer os.RemoveAll(ws)
	if _, err := os.Stat(ws + "/a/b/c.txt"); err != nil {
		t.Fatalf("nested file not written: %v", err)
	}
}
