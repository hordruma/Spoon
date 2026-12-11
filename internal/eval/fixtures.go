// SPDX-License-Identifier: Apache-2.0

package eval

// This file ships the concrete offline fixtures that run deterministically in
// `go test` and in CI. Each fixture pairs a Task with a ScriptedProvider whose
// canned tool calls solve it, so the whole engine loop (real fs/shell/test
// tools over a temp workspace) is exercised without a model or network.
//
// Growing the suite (IMPLEMENTATION_PLAN §16) means adding scenarios here (or,
// later, loading them from a curated on-disk fixture directory) — the Runner and
// Check machinery do not change.

// createFileScenario: the simplest capability check — the agent writes a new
// file with exact content. Exercises the fs tool's write op. Gate: the file
// exists and contains the requested marker.
func createFileScenario() Scenario {
	const path = "GREETING.txt"
	const content = "Hello, Spoon!\n"
	return Scenario{
		Task: Task{
			ID:     "create-file",
			Prompt: "Create a file named GREETING.txt containing the text: Hello, Spoon!",
			Files:  map[string]string{}, // bare workspace
			Check:  FileContains(path, "Hello, Spoon!"),
		},
		Provider: NewScriptedProvider(
			ToolCallStep("c1", "fs", map[string]any{
				"op":      "write",
				"path":    path,
				"content": content,
			}),
			EndTurnStep("Created GREETING.txt with the requested greeting."),
		),
	}
}

// fixGoTestScenario: a SWE-bench-style FAIL_TO_PASS task. The workspace is a tiny
// standalone Go module (no external dependencies, so it builds and tests fully
// offline) with a bug in Add: it subtracts instead of adds, so TestAdd fails. The
// agent edits the one wrong operator, then runs the suite via the test tool. Gate:
// `go test ./...` exits 0 in the fixed workspace.
func fixGoTestScenario() Scenario {
	const addGo = `package mathx

// Add returns the sum of a and b.
func Add(a, b int) int { return a - b }
`
	const addTestGo = `package mathx

import "testing"

func TestAdd(t *testing.T) {
	if got := Add(2, 3); got != 5 {
		t.Fatalf("Add(2, 3) = %d, want 5", got)
	}
}
`
	const goMod = "module example.com/mathx\n\ngo 1.26\n"
	return Scenario{
		Task: Task{
			ID:     "fix-go-test",
			Prompt: "The test in add_test.go is failing. Fix the Add function in add.go so the test passes, then run the tests.",
			Files: map[string]string{
				"go.mod":      goMod,
				"add.go":      addGo,
				"add_test.go": addTestGo,
			},
			Check: CommandSucceeds("go test ./..."),
		},
		Provider: NewScriptedProvider(
			ToolCallStep("c1", "fs", map[string]any{
				"op":       "edit",
				"path":     "add.go",
				"old_text": "return a - b",
				"new_text": "return a + b",
			}),
			ToolCallStep("c2", "test", map[string]any{"ecosystem": "go"}),
			EndTurnStep("Fixed Add to sum its operands; the Go test suite now passes."),
		),
	}
}

// OfflineScenarios returns the deterministic fixtures that run without a model or
// network. This is the set CI runs on every push/PR.
func OfflineScenarios() []Scenario {
	return []Scenario{
		createFileScenario(),
		fixGoTestScenario(),
	}
}

// OfflineTasks returns just the Task definitions of the offline fixtures, for a
// live eval that supplies its own real provider per task instead of the scripted
// one.
func OfflineTasks() []Task {
	scenarios := OfflineScenarios()
	tasks := make([]Task, 0, len(scenarios))
	for _, s := range scenarios {
		tasks = append(tasks, s.Task)
	}
	return tasks
}
