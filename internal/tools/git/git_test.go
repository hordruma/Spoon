// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/hordruma/spoon/internal/engine"
)

// gitOnPath reports whether the system git binary is available; exec-dependent
// subtests skip when it is not.
func gitOnPath(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	return p
}

// initRepo creates a fresh non-bare repository in a temp dir using go-git and
// returns the tool rooted there plus the worktree for direct manipulation.
func initRepo(t *testing.T) (*Tool, *gogit.Repository, *gogit.Worktree, string) {
	t.Helper()
	dir := t.TempDir()
	repo, err := gogit.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("Worktree: %v", err)
	}
	return New(dir, WithSignature("Tester", "tester@example.com")), repo, wt, dir
}

// writeFile writes content to name within dir and returns the base name.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", name, err)
	}
	return name
}

// makeCommit stages name and commits it, returning the commit hash.
func makeCommit(t *testing.T, wt *gogit.Worktree, name, msg string) string {
	t.Helper()
	if _, err := wt.Add(name); err != nil {
		t.Fatalf("Add %s: %v", name, err)
	}
	sig := &object.Signature{Name: "Tester", Email: "tester@example.com", When: time.Now()}
	h, err := wt.Commit(msg, &gogit.CommitOptions{Author: sig, Committer: sig})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	return h.String()
}

// call marshals args and runs Execute, failing the test on an infrastructure
// (Go) error, which no happy-path subtest expects.
func call(t *testing.T, tool *Tool, a map[string]any) engine.ToolResult {
	t.Helper()
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	res, err := tool.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("Execute returned infra error: %v", err)
	}
	return res
}

func TestSchemaIsValidJSON(t *testing.T) {
	var v any
	if err := json.Unmarshal((&Tool{}).Schema(), &v); err != nil {
		t.Fatalf("Schema is not valid JSON: %v", err)
	}
}

func TestClassify(t *testing.T) {
	tool := New(t.TempDir())
	tests := []struct {
		name string
		args map[string]any
		want engine.RiskLevel
	}{
		{"status is low", map[string]any{"op": "status"}, engine.RiskLow},
		{"diff is low", map[string]any{"op": "diff"}, engine.RiskLow},
		{"log is low", map[string]any{"op": "log"}, engine.RiskLow},
		{"branch list is low", map[string]any{"op": "branch"}, engine.RiskLow},
		{"branch create is medium", map[string]any{"op": "branch", "create": true, "name": "x"}, engine.RiskMedium},
		{"branch safe delete is medium", map[string]any{"op": "branch", "delete": true, "name": "x"}, engine.RiskMedium},
		{"branch force delete is destructive", map[string]any{"op": "branch", "delete": true, "force": true, "name": "x"}, engine.RiskDestructive},
		{"add is medium", map[string]any{"op": "add", "paths": []string{"a.txt"}}, engine.RiskMedium},
		{"commit is medium", map[string]any{"op": "commit", "message": "m"}, engine.RiskMedium},
		{"push normal is high", map[string]any{"op": "push"}, engine.RiskHigh},
		{"push force is destructive", map[string]any{"op": "push", "force": true}, engine.RiskDestructive},
		{"merge default is high", map[string]any{"op": "merge", "branch": "x"}, engine.RiskHigh},
		{"merge ff-only is medium", map[string]any{"op": "merge", "branch": "x", "ff_only": true}, engine.RiskMedium},
		{"pull default is high", map[string]any{"op": "pull"}, engine.RiskHigh},
		{"pull ff-only is medium", map[string]any{"op": "pull", "ff_only": true}, engine.RiskMedium},
		{"rebase is destructive", map[string]any{"op": "rebase", "branch": "x"}, engine.RiskDestructive},
		{"unknown op is medium", map[string]any{"op": "frobnicate"}, engine.RiskMedium},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.args)
			if got := tool.Classify(raw); got != tc.want {
				t.Fatalf("Classify(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestClassifyMalformedIsMedium(t *testing.T) {
	tool := New(t.TempDir())
	if got := tool.Classify(json.RawMessage(`{not json`)); got != engine.RiskMedium {
		t.Fatalf("malformed Classify = %v, want RiskMedium", got)
	}
}

func TestNameAndDescription(t *testing.T) {
	tool := New(t.TempDir())
	if tool.Name() != "git" {
		t.Fatalf("Name = %q, want git", tool.Name())
	}
	if strings.TrimSpace(tool.Description()) == "" {
		t.Fatal("Description is empty")
	}
}

// TestStatusDirtyToClean exercises the go-git status path across a
// dirty -> commit -> clean transition.
func TestStatusDirtyToClean(t *testing.T) {
	tool, _, wt, dir := initRepo(t)

	// Dirty: an untracked file.
	writeFile(t, dir, "hello.txt", "hi\n")
	res := call(t, tool, map[string]any{"op": "status"})
	if res.IsError {
		t.Fatalf("status errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hello.txt") {
		t.Fatalf("dirty status missing file: %q", res.Content)
	}
	if strings.Contains(res.Content, "working tree clean") {
		t.Fatalf("expected dirty, got clean: %q", res.Content)
	}

	// Commit it; the tree becomes clean.
	makeCommit(t, wt, "hello.txt", "add hello")
	res = call(t, tool, map[string]any{"op": "status"})
	if res.IsError {
		t.Fatalf("status errored: %s", res.Content)
	}
	if res.Content != "working tree clean" {
		t.Fatalf("expected clean tree, got: %q", res.Content)
	}
}

// TestLogShowsCommit verifies the go-git log path renders committed history.
func TestLogShowsCommit(t *testing.T) {
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "a.txt", "one\n")
	hash := makeCommit(t, wt, "a.txt", "first commit")

	res := call(t, tool, map[string]any{"op": "log"})
	if res.IsError {
		t.Fatalf("log errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "first commit") {
		t.Fatalf("log missing subject: %q", res.Content)
	}
	if !strings.Contains(res.Content, hash[:7]) {
		t.Fatalf("log missing short hash %s: %q", hash[:7], res.Content)
	}
}

func TestLogEmptyRepo(t *testing.T) {
	tool, _, _, _ := initRepo(t)
	res := call(t, tool, map[string]any{"op": "log"})
	if res.IsError {
		t.Fatalf("log on empty repo errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "no commits") {
		t.Fatalf("expected 'no commits yet', got: %q", res.Content)
	}
}

// TestCommit exercises the go-git commit path and its empty-commit guard.
func TestCommit(t *testing.T) {
	tool, repo, wt, dir := initRepo(t)

	// Nothing to commit yet.
	res := call(t, tool, map[string]any{"op": "commit", "message": "empty"})
	if !res.IsError {
		t.Fatalf("expected empty-commit error, got ok: %q", res.Content)
	}

	// Missing message is a model-visible error.
	res = call(t, tool, map[string]any{"op": "commit", "message": "   "})
	if !res.IsError {
		t.Fatalf("expected blank-message error, got ok: %q", res.Content)
	}

	// Stage a file and commit via the tool.
	writeFile(t, dir, "b.txt", "two\n")
	if _, err := wt.Add("b.txt"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	res = call(t, tool, map[string]any{"op": "commit", "message": "add b"})
	if res.IsError {
		t.Fatalf("commit errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "add b") {
		t.Fatalf("commit result missing subject: %q", res.Content)
	}

	// HEAD now resolves and carries the Spoon-configured author.
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head after commit: %v", err)
	}
	c, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if c.Author.Name != "Tester" || c.Author.Email != "tester@example.com" {
		t.Fatalf("author = %s <%s>, want Tester", c.Author.Name, c.Author.Email)
	}
}

// TestAddStagesUntracked exercises the exec-git add path with untracked files.
func TestAddStagesUntracked(t *testing.T) {
	if gitOnPath(t) == "" {
		t.Skip("system git not on PATH")
	}
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "tracked.txt", "base\n")
	makeCommit(t, wt, "tracked.txt", "base")
	writeFile(t, dir, "new.txt", "fresh\n")

	res := call(t, tool, map[string]any{"op": "add", "paths": []string{"new.txt"}})
	if res.IsError {
		t.Fatalf("add errored: %s", res.Content)
	}
	st, err := wt.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.File("new.txt").Staging != gogit.Added {
		t.Fatalf("new.txt staging = %c, want A", st.File("new.txt").Staging)
	}

	// "." stages everything remaining.
	writeFile(t, dir, "another.txt", "more\n")
	res = call(t, tool, map[string]any{"op": "add", "paths": []string{"."}})
	if res.IsError {
		t.Fatalf("add . errored: %s", res.Content)
	}
	st, err = wt.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.File("another.txt").Staging != gogit.Added {
		t.Fatalf("another.txt staging = %c, want A", st.File("another.txt").Staging)
	}
}

// TestAddRejectsUnsafePaths verifies the pathspec guard runs before git does.
func TestAddRejectsUnsafePaths(t *testing.T) {
	tool := New(t.TempDir())
	tests := []struct {
		name  string
		paths []string
	}{
		{"no paths", nil},
		{"empty path", []string{""}},
		{"absolute path", []string{string(filepath.Separator) + "etc"}},
		{"parent escape", []string{"../outside"}},
		{"cleaned parent escape", []string{"a/../../outside"}},
		{"leading dash", []string{"-f"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := call(t, tool, map[string]any{"op": "add", "paths": tc.paths})
			if !res.IsError {
				t.Fatalf("expected rejection, got ok: %q", res.Content)
			}
		})
	}
}

// TestCommitAllStagesUntracked verifies all=true commits files the agent just
// wrote, not only tracked modifications.
func TestCommitAllStagesUntracked(t *testing.T) {
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "base.txt", "base\n")
	makeCommit(t, wt, "base.txt", "base")
	writeFile(t, dir, "untracked.txt", "new\n")

	res := call(t, tool, map[string]any{"op": "commit", "message": "commit all", "all": true})
	if res.IsError {
		t.Fatalf("commit all errored: %s", res.Content)
	}
	st, err := wt.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.IsClean() {
		t.Fatalf("worktree not clean after commit all: %v", st)
	}
}

// TestBranchCreateAndList exercises the go-git branch create + list paths.
func TestBranchCreateAndList(t *testing.T) {
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "c.txt", "three\n")
	makeCommit(t, wt, "c.txt", "base")

	res := call(t, tool, map[string]any{"op": "branch", "create": true, "name": "feature"})
	if res.IsError {
		t.Fatalf("branch create errored: %s", res.Content)
	}

	// Re-creating the same branch is a model-visible error.
	res = call(t, tool, map[string]any{"op": "branch", "create": true, "name": "feature"})
	if !res.IsError {
		t.Fatalf("expected already-exists error, got ok: %q", res.Content)
	}

	// Create with no name is rejected.
	res = call(t, tool, map[string]any{"op": "branch", "create": true})
	if !res.IsError {
		t.Fatalf("expected missing-name error, got ok: %q", res.Content)
	}

	// Listing shows the new branch.
	res = call(t, tool, map[string]any{"op": "branch"})
	if res.IsError {
		t.Fatalf("branch list errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "feature") {
		t.Fatalf("branch list missing feature: %q", res.Content)
	}
}

// TestDiffRange exercises the go-git committed-range diff (no system git).
func TestDiffRange(t *testing.T) {
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "d.txt", "line one\n")
	makeCommit(t, wt, "d.txt", "first")
	writeFile(t, dir, "d.txt", "line one\nline two\n")
	makeCommit(t, wt, "d.txt", "second")

	res := call(t, tool, map[string]any{"op": "diff", "from": "HEAD~1", "to": "HEAD"})
	if res.IsError {
		t.Fatalf("diff range errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "line two") {
		t.Fatalf("diff missing added line: %q", res.Content)
	}

	// Unresolvable revision is a model-visible error.
	res = call(t, tool, map[string]any{"op": "diff", "from": "does-not-exist"})
	if !res.IsError {
		t.Fatalf("expected bad-revision error, got ok: %q", res.Content)
	}
}

// TestDiffWorkingTree exercises the exec-git working-tree diff path.
func TestDiffWorkingTree(t *testing.T) {
	if gitOnPath(t) == "" {
		t.Skip("system git not on PATH")
	}
	tool, _, wt, dir := initRepo(t)
	writeFile(t, dir, "e.txt", "original\n")
	makeCommit(t, wt, "e.txt", "base")
	writeFile(t, dir, "e.txt", "modified\n")

	res := call(t, tool, map[string]any{"op": "diff"})
	if res.IsError {
		t.Fatalf("working-tree diff errored: %s", res.Content)
	}
	if !strings.Contains(res.Content, "modified") {
		t.Fatalf("diff missing change: %q", res.Content)
	}
}

// TestMergeFastForward exercises the exec-git merge path with a real FF merge.
func TestMergeFastForward(t *testing.T) {
	if gitOnPath(t) == "" {
		t.Skip("system git not on PATH")
	}
	tool, repo, wt, dir := initRepo(t)
	writeFile(t, dir, "f.txt", "base\n")
	makeCommit(t, wt, "f.txt", "base commit")

	// Capture the default branch (go-git PlainInit uses master/main per config).
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	defaultBranch := head.Name()

	// Create a feature branch, check it out, add a commit.
	res := call(t, tool, map[string]any{"op": "branch", "create": true, "name": "feature"})
	if res.IsError {
		t.Fatalf("branch create errored: %s", res.Content)
	}
	if err := wt.Checkout(&gogit.CheckoutOptions{Branch: plumbing.NewBranchReferenceName("feature")}); err != nil {
		t.Fatalf("checkout feature: %v", err)
	}
	writeFile(t, dir, "g.txt", "feature work\n")
	makeCommit(t, wt, "g.txt", "feature commit")

	// Back to the default branch and FF-merge feature.
	if err := wt.Checkout(&gogit.CheckoutOptions{Branch: defaultBranch}); err != nil {
		t.Fatalf("checkout default: %v", err)
	}
	res = call(t, tool, map[string]any{"op": "merge", "branch": "feature", "ff_only": true})
	if res.IsError {
		t.Fatalf("ff merge errored: %s", res.Content)
	}
}

// TestMergeMissingBranch verifies the argument guard without needing git.
func TestMergeMissingBranch(t *testing.T) {
	tool := New(t.TempDir())
	res := call(t, tool, map[string]any{"op": "merge"})
	if !res.IsError {
		t.Fatalf("expected missing-branch error, got ok: %q", res.Content)
	}
}

// TestRefInjectionRejected verifies that a model-supplied ref beginning with a
// dash (the option-injection surface, e.g. --upload-pack=...) is refused before
// git ever runs, for every subcommand that passes a ref to system git.
func TestRefInjectionRejected(t *testing.T) {
	tool := New(t.TempDir())
	cases := []map[string]any{
		{"op": "merge", "branch": "--upload-pack=touch /tmp/x"},
		{"op": "rebase", "branch": "--exec=touch /tmp/x"},
		{"op": "pull", "remote": "--upload-pack=touch /tmp/x"},
		{"op": "pull", "branch": "-oProxyCommand=evil"},
		{"op": "branch", "delete": true, "name": "--all"},
	}
	for _, args := range cases {
		res := call(t, tool, args)
		if !res.IsError {
			t.Fatalf("expected ref injection to be rejected for %v, got ok: %q", args, res.Content)
		}
		if !strings.Contains(res.Content, "'-'") && !strings.Contains(res.Content, "begin") {
			t.Errorf("expected a leading-dash rejection message for %v, got %q", args, res.Content)
		}
	}
}

// TestRebaseCommandShape guards the distinction between runGit's human-readable
// action label and the actual git subcommand in its variadic arguments.
func TestRebaseCommandShape(t *testing.T) {
	gitPath := gitOnPath(t)
	if gitPath == "" {
		t.Skip("system git not available")
	}
	_, _, wt, dir := initRepo(t)
	writeFile(t, dir, "rebase.txt", "base\n")
	makeCommit(t, wt, "rebase.txt", "base")
	tool := New(dir, WithGitBinary(gitPath), WithSignature("Tester", "tester@example.com"))
	res := call(t, tool, map[string]any{"op": "rebase", "branch": "HEAD"})
	if res.IsError {
		t.Fatalf("rebase HEAD failed: %s", res.Content)
	}
}

// TestGitAbsentDegrades verifies exec-only ops degrade to a model-visible error
// (not a panic or Go error) when git is not available.
func TestGitAbsentDegrades(t *testing.T) {
	tool, _, wt, dir := initRepo(t)
	// Force the git-absent path regardless of the host.
	tool = New(dir, WithSignature("Tester", "tester@example.com"), WithGitBinary(""))
	writeFile(t, dir, "h.txt", "x\n")
	makeCommit(t, wt, "h.txt", "base")

	for _, op := range []map[string]any{
		{"op": "merge", "branch": "feature"},
		{"op": "rebase", "branch": "feature"},
		{"op": "diff"}, // working-tree diff needs system git
	} {
		res := call(t, tool, op)
		if !res.IsError {
			t.Fatalf("op %v: expected graceful error with git absent, got ok: %q", op, res.Content)
		}
		if !strings.Contains(res.Content, "git binary was not found") {
			t.Fatalf("op %v: unexpected message: %q", op, res.Content)
		}
	}
}

// TestNotARepository verifies opening a non-repo directory is model-visible.
func TestNotARepository(t *testing.T) {
	tool := New(t.TempDir())
	res := call(t, tool, map[string]any{"op": "status"})
	if !res.IsError {
		t.Fatalf("expected not-a-repository error, got ok: %q", res.Content)
	}
	if !strings.Contains(res.Content, "not a git repository") {
		t.Fatalf("unexpected message: %q", res.Content)
	}
}

func TestUnknownAndMissingOp(t *testing.T) {
	tool := New(t.TempDir())
	if res := call(t, tool, map[string]any{}); !res.IsError {
		t.Fatalf("missing op: expected error, got ok: %q", res.Content)
	}
	if res := call(t, tool, map[string]any{"op": "frobnicate"}); !res.IsError {
		t.Fatalf("unknown op: expected error, got ok: %q", res.Content)
	}
}

func TestMalformedArgs(t *testing.T) {
	tool := New(t.TempDir())
	res, err := tool.Execute(context.Background(), json.RawMessage(`{bad`))
	if err != nil {
		t.Fatalf("malformed args should be model-visible, got infra error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error result for malformed args, got: %q", res.Content)
	}
}

// TestContextCancelled verifies cancellation surfaces as a Go (infra) error.
func TestContextCancelled(t *testing.T) {
	tool, _, _, _ := initRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tool.Execute(ctx, mustJSON(map[string]any{"op": "status"}))
	if err == nil {
		t.Fatal("expected infra error on cancelled context")
	}
}

// -- test helpers --------------------------------------------------------------

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
