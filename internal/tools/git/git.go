// SPDX-License-Identifier: Apache-2.0

// Package git implements the `git` engine.Tool: a hybrid version-control tool the
// agent invokes to inspect and mutate a repository.
//
// It follows the stack decision in IMPLEMENTATION_PLAN §1/§3.3: use the pure-Go
// github.com/go-git/go-git/v5 for reads and common operations it renders
// faithfully (status, ref-range diff, log, branch list/create, commit,
// push — including force via a "+" refspec / PushOptions.Force), and shell out
// to the system `git` binary only for what go-git cannot do faithfully:
//
//   - merge (go-git's Merge is fast-forward-only and otherwise incomplete),
//   - rebase (unimplemented in go-git),
//   - non-fast-forward pull (go-git returns ErrNonFastForwardUpdate),
//   - working-tree / staged textual diff (go-git has no faithful `git diff` of
//     the working tree; it only diffs committed trees),
//   - branch delete (go-git does not honour git's merged-safety check).
//
// The system `git` binary is detected once at construction. If it is absent, the
// go-git paths keep working and the exec-only operations degrade gracefully by
// returning a model-visible ToolResult{IsError:true} rather than panicking.
//
// Fail-loud semantics (IMPLEMENTATION_PLAN §0.8): a git operation that runs but
// fails in a way the model should see and correct (merge conflict, nothing to
// commit, not a repository, malformed args) is reported as
// ToolResult{IsError:true}. A genuine infrastructure failure (context
// cancellation, or the git binary failing to spawn when it was present and
// required) is returned as a Go error so the loop halts loudly.
//
// The package is cgo-free: go-git is pure Go and the system git is reached via
// os/exec.
package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/tools/sandbox"
)

// toolName is the identifier the model uses to call this tool.
const toolName = "git"

// operation names accepted by the `op` argument.
const (
	opStatus = "status"
	opDiff   = "diff"
	opLog    = "log"
	opBranch = "branch"
	opAdd    = "add"
	opCommit = "commit"
	opMerge  = "merge"
	opRebase = "rebase"
	opPull   = "pull"
	opPush   = "push"
)

// defaultLogMax bounds `log` output when the caller does not specify max.
const defaultLogMax = 20

// Tool is the concrete git tool. It is safe for concurrent use: it holds only
// immutable configuration and opens the repository fresh on each Execute.
type Tool struct {
	repoDir    string // working directory of the target repository
	gitPath    string // resolved system git binary, "" if not on PATH
	gitPathSet bool   // true once gitPath was set explicitly (incl. to "") — suppresses PATH detection
	// authorName/authorEmail override the commit identity. When empty the repo
	// config is consulted, then a Spoon default is used, so commits always
	// succeed even in fresh temp repos without a configured identity.
	authorName  string
	authorEmail string
}

// Option customises a Tool at construction.
type Option func(*Tool)

// WithGitBinary overrides system-git detection with an explicit path. Primarily
// for tests; pass "" to force the git-absent degradation path.
func WithGitBinary(path string) Option {
	return func(t *Tool) { t.gitPath = path; t.gitPathSet = true }
}

// WithSignature sets the identity used for commits made through this tool,
// taking precedence over the repository's own git config.
func WithSignature(name, email string) Option {
	return func(t *Tool) { t.authorName = name; t.authorEmail = email }
}

// New constructs a git Tool rooted at repoDir. It detects the system `git`
// binary on PATH once; if absent, exec-only operations degrade gracefully
// (they never panic). It never returns an error: an unusable repoDir is
// surfaced per-invocation from Execute, not at construction.
func New(repoDir string, opts ...Option) *Tool {
	t := &Tool{repoDir: repoDir}
	for _, opt := range opts {
		opt(t)
	}
	if !t.gitPathSet {
		if p, err := exec.LookPath("git"); err == nil {
			t.gitPath = p
		}
	}
	return t
}

// Name implements engine.Tool.
func (t *Tool) Name() string { return toolName }

// Keywords declares this tool's capabilities for registry resolution and
// conflict detection (engine.Keyworder).
func (t *Tool) Keywords() []string { return []string{"git", "commit", "diff", "branch"} }

// Description implements engine.Tool.
func (t *Tool) Description() string {
	return "Run a git operation on the workspace repository. Select the operation " +
		"with `op`: status (working-tree state), diff (uncommitted changes, or a " +
		"commit range via from/to), log (recent commits), branch (list, or create " +
		"with create=true, or delete with delete=true), add (stage paths, including " +
		"untracked files; \".\" stages everything), commit (message required; " +
		"all=true stages every change, including untracked files, first), " +
		"merge, rebase, pull, push (remote/branch, force optional). Reversible reads " +
		"are safe; merge/rebase/pull mutate the working tree and force-push rewrites " +
		"remote history."
}

// schema is the JSON Schema for the tool's arguments. It is built once.
var schema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["op"],
  "properties": {
    "op": {
      "type": "string",
      "enum": ["status", "diff", "log", "branch", "add", "commit", "merge", "rebase", "pull", "push"],
      "description": "The git operation to perform."
    },
    "paths": {
      "type": "array",
      "items": {"type": "string"},
      "description": "add: workspace-relative paths to stage, including untracked files (\".\" stages everything). Absolute paths, \"..\", and a leading \"-\" are rejected."
    },
    "message": {
      "type": "string",
      "description": "commit: the commit message (required for op=commit)."
    },
    "all": {
      "type": "boolean",
      "description": "commit: stage every change in the worktree — including new untracked files — before committing ('git add -A' semantics)."
    },
    "name": {
      "type": "string",
      "description": "branch: the branch name to create (with create=true) or delete (with delete=true)."
    },
    "create": {
      "type": "boolean",
      "description": "branch: create a new branch named 'name' pointing at HEAD."
    },
    "delete": {
      "type": "boolean",
      "description": "branch: delete the branch named 'name'. Refuses unmerged branches unless force=true."
    },
    "from": {
      "type": "string",
      "description": "diff: base revision (e.g. 'HEAD~1', a branch, or a commit hash). When set, diffs committed trees via go-git instead of the working tree."
    },
    "to": {
      "type": "string",
      "description": "diff: target revision for the range; defaults to HEAD when only 'from' is given."
    },
    "staged": {
      "type": "boolean",
      "description": "diff: show staged changes ('git diff --cached') instead of unstaged working-tree changes. Ignored when 'from' is set."
    },
    "remote": {
      "type": "string",
      "description": "push/pull: the remote name (default 'origin')."
    },
    "branch": {
      "type": "string",
      "description": "push/pull: the branch/ref to push or pull; merge/rebase: the branch/ref to merge in or rebase onto. Defaults to the current branch for push/pull."
    },
    "force": {
      "type": "boolean",
      "description": "push: force-update the remote branch even if not a fast-forward (rewrites remote history — destructive). branch: force-delete an unmerged branch."
    },
    "ff_only": {
      "type": "boolean",
      "description": "merge/pull: only proceed if the update is a fast-forward; fail cleanly otherwise. Safer than a full merge."
    },
    "max": {
      "type": "integer",
      "minimum": 1,
      "description": "log: maximum number of commits to show (default 20)."
    }
  }
}`)

// Schema implements engine.Tool.
func (t *Tool) Schema() json.RawMessage { return schema }

// args is the parsed argument shape shared by Classify and Execute.
type args struct {
	Op      string   `json:"op"`
	Paths   []string `json:"paths"`
	Message string   `json:"message"`
	All     bool     `json:"all"`
	Name    string   `json:"name"`
	Create  bool     `json:"create"`
	Delete  bool     `json:"delete"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Staged  bool     `json:"staged"`
	Remote  string   `json:"remote"`
	Branch  string   `json:"branch"`
	Force   bool     `json:"force"`
	FFOnly  bool     `json:"ff_only"`
	Max     int      `json:"max"`
}

// Classify implements engine.Tool. It is pure and side-effect-free: it inspects
// the concrete arguments and returns their risk band. On any parse ambiguity it
// is conservative (never under-reports), erring toward RiskMedium.
//
// Risk table:
//
//	status                        -> Low
//	diff                          -> Low
//	log                           -> Low
//	branch (list)                 -> Low
//	branch (create)               -> Medium
//	branch (delete, safe)         -> Medium
//	branch (delete, force)        -> Destructive  (drops an unmerged branch)
//	add                           -> Medium
//	commit                        -> Medium
//	push (normal)                 -> Medium
//	push (force)                  -> Destructive  (rewrites remote history)
//	merge (ff_only)               -> Medium
//	merge (default)               -> High         (may create a merge commit / conflict)
//	pull (ff_only)                -> Medium
//	pull (default)                -> High         (network + merge; may be non-FF)
//	rebase                        -> Destructive  (rewrites local history)
func (t *Tool) Classify(input json.RawMessage) engine.RiskLevel {
	var a args
	if err := json.Unmarshal(input, &a); err != nil {
		// Malformed args: we cannot see what is being asked, so assume a
		// mutating op and gate it.
		return engine.RiskMedium
	}
	switch a.Op {
	case opStatus, opDiff, opLog:
		return engine.RiskLow
	case opBranch:
		switch {
		case a.Delete && a.Force:
			return engine.RiskDestructive
		case a.Delete:
			return engine.RiskMedium
		case a.Create:
			return engine.RiskMedium
		default:
			return engine.RiskLow // listing branches is read-only
		}
	case opAdd, opCommit:
		return engine.RiskMedium
	case opPush:
		if a.Force {
			return engine.RiskDestructive
		}
		// A plain push publishes local history to a remote — a network mutation
		// outside the workspace — so it is gated (RiskHigh), not silent.
		return engine.RiskHigh
	case opMerge:
		if a.FFOnly {
			return engine.RiskMedium
		}
		return engine.RiskHigh
	case opPull:
		if a.FFOnly {
			return engine.RiskMedium
		}
		return engine.RiskHigh
	case opRebase:
		return engine.RiskDestructive
	default:
		// Unknown op: conservative default.
		return engine.RiskMedium
	}
}

// Execute implements engine.Tool. See package doc for the fail-loud contract.
func (t *Tool) Execute(ctx context.Context, input json.RawMessage) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err // infra: caller cancelled
	}

	var a args
	if err := json.Unmarshal(input, &a); err != nil {
		return errResult(fmt.Sprintf("invalid git arguments: %v", err)), nil
	}
	if a.Op == "" {
		return errResult("missing required argument \"op\""), nil
	}

	switch a.Op {
	case opStatus:
		return t.status(ctx)
	case opDiff:
		return t.diff(ctx, a)
	case opLog:
		return t.log(ctx, a)
	case opBranch:
		return t.branch(ctx, a)
	case opAdd:
		return t.add(ctx, a)
	case opCommit:
		return t.commit(ctx, a)
	case opMerge:
		return t.merge(ctx, a)
	case opRebase:
		return t.rebase(ctx, a)
	case opPull:
		return t.pull(ctx, a)
	case opPush:
		return t.push(ctx, a)
	default:
		return errResult(fmt.Sprintf("unknown op %q", a.Op)), nil
	}
}

// -- go-git-backed operations --------------------------------------------------

// open opens the repository with go-git, translating "not a repository" into a
// model-visible error rather than a Go error.
func (t *Tool) open() (*gogit.Repository, engine.ToolResult, bool) {
	repo, err := gogit.PlainOpen(t.repoDir)
	if err != nil {
		if errors.Is(err, gogit.ErrRepositoryNotExists) {
			return nil, errResult(fmt.Sprintf("%q is not a git repository", t.repoDir)), false
		}
		return nil, errResult(fmt.Sprintf("cannot open repository: %v", err)), false
	}
	return repo, engine.ToolResult{}, true
}

func (t *Tool) status(ctx context.Context) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	wt, err := repo.Worktree()
	if err != nil {
		return errResult(fmt.Sprintf("cannot access worktree: %v", err)), nil
	}
	st, err := wt.Status()
	if err != nil {
		return errResult(fmt.Sprintf("cannot compute status: %v", err)), nil
	}
	return okResult(renderStatus(st)), nil
}

// renderStatus produces a deterministic porcelain-style listing.
func renderStatus(st gogit.Status) string {
	if st.IsClean() {
		return "working tree clean"
	}
	paths := make([]string, 0, len(st))
	for p := range st {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		fs := st[p]
		// Two-column porcelain code: staging then worktree.
		fmt.Fprintf(&b, "%c%c %s", byte(fs.Staging), byte(fs.Worktree), p)
		if fs.Extra != "" {
			fmt.Fprintf(&b, " -> %s", fs.Extra)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func (t *Tool) log(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	max := a.Max
	if max <= 0 {
		max = defaultLogMax
	}
	iter, err := repo.Log(&gogit.LogOptions{Order: gogit.LogOrderCommitterTime})
	if err != nil {
		// Empty repositories have no HEAD; report it model-visibly.
		if errors.Is(err, plumbing.ErrReferenceNotFound) {
			return okResult("no commits yet"), nil
		}
		return errResult(fmt.Sprintf("cannot read log: %v", err)), nil
	}
	defer iter.Close()

	var b strings.Builder
	count := 0
	err = iter.ForEach(func(c *object.Commit) error {
		if count >= max {
			return errStopIter
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		subject := strings.SplitN(strings.TrimSpace(c.Message), "\n", 2)[0]
		fmt.Fprintf(&b, "%s %s <%s> %s  %s\n",
			c.Hash.String()[:7],
			c.Author.Name,
			c.Author.Email,
			c.Author.When.Format(time.RFC3339),
			subject,
		)
		count++
		return nil
	})
	if err != nil && !errors.Is(err, errStopIter) {
		if ce := ctx.Err(); ce != nil {
			return engine.ToolResult{}, ce // infra: cancellation
		}
		return errResult(fmt.Sprintf("cannot iterate log: %v", err)), nil
	}
	if count == 0 {
		return okResult("no commits yet"), nil
	}
	return okResult(strings.TrimRight(b.String(), "\n")), nil
}

// errStopIter is a sentinel to break out of a go-git ForEach early.
var errStopIter = errors.New("stop iteration")

func (t *Tool) branch(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	switch {
	case a.Delete:
		// Delegate deletion to system git so the merged-safety check (-d vs -D)
		// is honoured; go-git does not perform it.
		return t.branchDelete(ctx, a)
	case a.Create:
		return t.branchCreate(a)
	default:
		return t.branchList()
	}
}

func (t *Tool) branchList() (engine.ToolResult, error) {
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	head, err := repo.Head()
	var current string
	if err == nil {
		current = head.Name().Short()
	}
	iter, err := repo.Branches()
	if err != nil {
		return errResult(fmt.Sprintf("cannot list branches: %v", err)), nil
	}
	defer iter.Close()

	var names []string
	if e := iter.ForEach(func(ref *plumbing.Reference) error {
		names = append(names, ref.Name().Short())
		return nil
	}); e != nil {
		return errResult(fmt.Sprintf("cannot list branches: %v", e)), nil
	}
	if len(names) == 0 {
		return okResult("no branches"), nil
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		marker := "  "
		if n == current {
			marker = "* "
		}
		fmt.Fprintf(&b, "%s%s\n", marker, n)
	}
	return okResult(strings.TrimRight(b.String(), "\n")), nil
}

func (t *Tool) branchCreate(a args) (engine.ToolResult, error) {
	if a.Name == "" {
		return errResult("branch create requires \"name\""), nil
	}
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	refName := plumbing.NewBranchReferenceName(a.Name)
	if _, err := repo.Reference(refName, false); err == nil {
		return errResult(fmt.Sprintf("branch %q already exists", a.Name)), nil
	}
	head, err := repo.Head()
	if err != nil {
		return errResult(fmt.Sprintf("cannot resolve HEAD to branch from: %v", err)), nil
	}
	ref := plumbing.NewHashReference(refName, head.Hash())
	if err := repo.Storer.SetReference(ref); err != nil {
		return errResult(fmt.Sprintf("cannot create branch: %v", err)), nil
	}
	return okResult(fmt.Sprintf("created branch %q at %s", a.Name, head.Hash().String()[:7])), nil
}

// add stages the given paths — untracked files included — via system git
// (git add -- <paths>), so staging matches git's ignore and pathspec rules.
func (t *Tool) add(ctx context.Context, a args) (engine.ToolResult, error) {
	if len(a.Paths) == 0 {
		return errResult("add requires a non-empty \"paths\" array (use [\".\"] to stage everything)"), nil
	}
	for _, p := range a.Paths {
		if err := validAddPath(p); err != nil {
			return errResult(err.Error()), nil
		}
	}
	gitArgs := append([]string{"add", "--"}, a.Paths...)
	out, res, err := t.runGit(ctx, "add", gitArgs...)
	if err != nil {
		return engine.ToolResult{}, err
	}
	if res != nil {
		return *res, nil
	}
	return okResult(nonEmpty(out, fmt.Sprintf("staged %d path(s)", len(a.Paths)))), nil
}

// validAddPath rejects a model-supplied pathspec that could escape the
// workspace (absolute, or ".." after cleaning) or be parsed as a git flag
// (leading "-"); "." is allowed to stage everything.
func validAddPath(p string) error {
	if p == "" {
		return errors.New("git add: empty path is not allowed")
	}
	if strings.HasPrefix(p, "-") {
		return fmt.Errorf("git add: refusing path %q: must not begin with '-'", p)
	}
	if filepath.IsAbs(p) {
		return fmt.Errorf("git add: path %q must be workspace-relative", p)
	}
	clean := filepath.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("git add: path %q escapes the workspace", p)
	}
	return nil
}

func (t *Tool) commit(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	if strings.TrimSpace(a.Message) == "" {
		return errResult("commit requires a non-empty \"message\""), nil
	}
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	wt, err := repo.Worktree()
	if err != nil {
		return errResult(fmt.Sprintf("cannot access worktree: %v", err)), nil
	}
	sig := t.signature(repo)
	if a.All {
		// CommitOptions.All only stages tracked modifications; staging with
		// AddOptions.All ('git add -A' semantics) also picks up files the agent
		// just created.
		if err := wt.AddWithOptions(&gogit.AddOptions{All: true}); err != nil {
			return errResult(fmt.Sprintf("stage all changes: %v", err)), nil
		}
	}
	hash, err := wt.Commit(a.Message, &gogit.CommitOptions{
		All:       a.All,
		Author:    sig,
		Committer: sig,
	})
	if err != nil {
		if errors.Is(err, gogit.ErrEmptyCommit) {
			return errResult("nothing to commit: no staged changes (use all=true to stage every change first)"), nil
		}
		return errResult(fmt.Sprintf("commit failed: %v", err)), nil
	}
	return okResult(fmt.Sprintf("committed %s: %s", hash.String()[:7], firstLine(a.Message))), nil
}

// signature resolves the commit identity: an explicit WithSignature wins, then
// the repository config, then a Spoon default so commits always have an author.
func (t *Tool) signature(repo *gogit.Repository) *object.Signature {
	name, email := t.authorName, t.authorEmail
	if name == "" || email == "" {
		if cfg, err := repo.Config(); err == nil {
			if name == "" {
				name = cfg.User.Name
			}
			if email == "" {
				email = cfg.User.Email
			}
		}
	}
	if name == "" {
		name = "Spoon Agent"
	}
	if email == "" {
		email = "spoon@localhost"
	}
	return &object.Signature{Name: name, Email: email, When: time.Now()}
}

func (t *Tool) diff(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	// A revision range is a pure read of committed trees: go-git renders it
	// faithfully with no dependency on the system git binary.
	if a.From != "" {
		return t.diffRange(a)
	}
	// Working-tree / staged textual diff: go-git cannot produce this faithfully,
	// so delegate to system git.
	gitArgs := []string{"diff"}
	if a.Staged {
		gitArgs = append(gitArgs, "--cached")
	}
	out, res, err := t.runGit(ctx, "diff working tree", gitArgs...)
	if err != nil {
		return engine.ToolResult{}, err
	}
	if res != nil {
		return *res, nil
	}
	if strings.TrimSpace(out) == "" {
		return okResult("no changes"), nil
	}
	return okResult(out), nil
}

func (t *Tool) diffRange(a args) (engine.ToolResult, error) {
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	fromC, r, ok := resolveCommit(repo, a.From)
	if !ok {
		return r, nil
	}
	toRev := a.To
	if toRev == "" {
		toRev = "HEAD"
	}
	toC, r, ok := resolveCommit(repo, toRev)
	if !ok {
		return r, nil
	}
	patch, err := fromC.Patch(toC)
	if err != nil {
		return errResult(fmt.Sprintf("cannot compute diff: %v", err)), nil
	}
	s := patch.String()
	if strings.TrimSpace(s) == "" {
		return okResult("no changes"), nil
	}
	return okResult(s), nil
}

// resolveCommit resolves a revision string to its commit object, returning a
// model-visible error result on failure.
func resolveCommit(repo *gogit.Repository, rev string) (*object.Commit, engine.ToolResult, bool) {
	h, err := repo.ResolveRevision(plumbing.Revision(rev))
	if err != nil {
		return nil, errResult(fmt.Sprintf("cannot resolve revision %q: %v", rev, err)), false
	}
	c, err := repo.CommitObject(*h)
	if err != nil {
		return nil, errResult(fmt.Sprintf("cannot load commit %s: %v", h.String()[:7], err)), false
	}
	return c, engine.ToolResult{}, true
}

func (t *Tool) push(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	remote := a.Remote
	if remote == "" {
		remote = "origin"
	}
	opts := &gogit.PushOptions{RemoteName: remote, Force: a.Force}

	// Build an explicit refspec for the target branch when known so force
	// pushes carry the leading "+" and the intent is unambiguous.
	branch := a.Branch
	if branch == "" {
		if head, err := repo.Head(); err == nil && head.Name().IsBranch() {
			branch = head.Name().Short()
		}
	}
	if branch != "" {
		spec := fmt.Sprintf("refs/heads/%s:refs/heads/%s", branch, branch)
		if a.Force {
			spec = "+" + spec
		}
		opts.RefSpecs = []config.RefSpec{config.RefSpec(spec)}
	}

	err := repo.PushContext(ctx, opts)
	switch {
	case err == nil:
		return okResult(fmt.Sprintf("pushed to %s", remote)), nil
	case errors.Is(err, gogit.NoErrAlreadyUpToDate):
		return okResult("everything up-to-date"), nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return engine.ToolResult{}, err // infra: cancellation/timeout
	default:
		// Remote-not-found, auth, non-fast-forward rejection, network: the model
		// should see and react to these.
		return errResult(fmt.Sprintf("push failed: %v", err)), nil
	}
}

// -- system-git-backed operations ----------------------------------------------

func (t *Tool) merge(ctx context.Context, a args) (engine.ToolResult, error) {
	target := firstNonEmpty(a.Branch, a.Name)
	if target == "" {
		return errResult("merge requires a \"branch\" to merge in"), nil
	}
	if err := validRef(target); err != nil {
		return errResult(err.Error()), nil
	}
	gitArgs := []string{"merge"}
	if a.FFOnly {
		gitArgs = append(gitArgs, "--ff-only")
	}
	// "--" stops git option parsing so a ref can never be read as a flag.
	gitArgs = append(gitArgs, "--", target)
	out, res, err := t.runGit(ctx, "merge", gitArgs...)
	if err != nil {
		return engine.ToolResult{}, err
	}
	if res != nil {
		// Non-zero exit (e.g. conflict, non-fast-forward under --ff-only) with
		// the git output attached for the model.
		return *res, nil
	}
	return okResult(nonEmpty(out, fmt.Sprintf("merged %s", target))), nil
}

func (t *Tool) rebase(ctx context.Context, a args) (engine.ToolResult, error) {
	onto := firstNonEmpty(a.Branch, a.Name)
	if onto == "" {
		return errResult("rebase requires a \"branch\" to rebase onto"), nil
	}
	if err := validRef(onto); err != nil {
		return errResult(err.Error()), nil
	}
	out, res, err := t.runGit(ctx, "rebase", "rebase", "--", onto)
	if err != nil {
		return engine.ToolResult{}, err
	}
	if res != nil {
		return *res, nil
	}
	return okResult(nonEmpty(out, fmt.Sprintf("rebased onto %s", onto))), nil
}

func (t *Tool) pull(ctx context.Context, a args) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	remote := a.Remote
	if remote == "" {
		remote = "origin"
	}
	if err := validRef(remote); err != nil {
		return errResult(err.Error()), nil
	}
	if a.Branch != "" {
		if err := validRef(a.Branch); err != nil {
			return errResult(err.Error()), nil
		}
	}
	// FF-capable pulls can be handled by go-git. Try it first; fall back to
	// system git for the non-fast-forward case go-git cannot merge.
	repo, res, ok := t.open()
	if !ok {
		return res, nil
	}
	wt, err := repo.Worktree()
	if err != nil {
		return errResult(fmt.Sprintf("cannot access worktree: %v", err)), nil
	}
	pullOpts := &gogit.PullOptions{RemoteName: remote}
	if a.Branch != "" {
		pullOpts.ReferenceName = plumbing.NewBranchReferenceName(a.Branch)
	}
	err = wt.PullContext(ctx, pullOpts)
	switch {
	case err == nil:
		return okResult(fmt.Sprintf("pulled from %s (fast-forward)", remote)), nil
	case errors.Is(err, gogit.NoErrAlreadyUpToDate):
		return okResult("already up-to-date"), nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return engine.ToolResult{}, err // infra
	case a.FFOnly:
		// Caller asked for FF-only and go-git could not fast-forward.
		return errResult(fmt.Sprintf("fast-forward pull failed: %v", err)), nil
	case errors.Is(err, gogit.ErrNonFastForwardUpdate):
		// Delegate the real merge to system git.
		gitArgs := []string{"pull", remote}
		if a.Branch != "" {
			gitArgs = append(gitArgs, a.Branch)
		}
		out, r, gerr := t.runGit(ctx, "pull", gitArgs...)
		if gerr != nil {
			return engine.ToolResult{}, gerr
		}
		if r != nil {
			return *r, nil
		}
		return okResult(nonEmpty(out, fmt.Sprintf("pulled from %s", remote))), nil
	default:
		return errResult(fmt.Sprintf("pull failed: %v", err)), nil
	}
}

func (t *Tool) branchDelete(ctx context.Context, a args) (engine.ToolResult, error) {
	if a.Name == "" {
		return errResult("branch delete requires \"name\""), nil
	}
	if err := validRef(a.Name); err != nil {
		return errResult(err.Error()), nil
	}
	flag := "-d"
	if a.Force {
		flag = "-D"
	}
	out, res, err := t.runGit(ctx, "branch delete", "branch", flag, "--", a.Name)
	if err != nil {
		return engine.ToolResult{}, err
	}
	if res != nil {
		return *res, nil
	}
	return okResult(nonEmpty(out, fmt.Sprintf("deleted branch %q", a.Name))), nil
}

// runGit executes the system git binary in the repo directory.
//
// Return contract:
//   - (stdout, nil, nil)     : git ran and exited 0.
//   - ("", &ToolResult, nil) : either git ran and exited non-zero (conflict,
//     non-FF, ...) with the combined output attached, or the binary was never
//     found on PATH. Both are model-visible op-level failures (fail-loud §0.8),
//     not infrastructure.
//   - ("", nil, error)       : infrastructure failure — the context was
//     cancelled, or a present git binary failed to spawn. The loop halts loudly.
func (t *Tool) runGit(ctx context.Context, action string, gitArgs ...string) (string, *engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err // infra: cancellation
	}
	if t.gitPath == "" {
		r := errResult(fmt.Sprintf("cannot %s: the git binary was not found on PATH; this operation requires system git", action))
		return "", &r, nil
	}
	cmd := exec.CommandContext(ctx, t.gitPath, gitArgs...)
	cmd.Dir = t.repoDir
	cmd.Env = sandbox.Env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		// Context cancellation is infrastructure: fail loud.
		if ce := ctx.Err(); ce != nil {
			return "", nil, ce
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// git ran and rejected the operation (conflict, non-FF, etc.):
			// model-visible failure with the full output.
			combined := strings.TrimRight(stdout.String()+stderr.String(), "\n")
			msg := fmt.Sprintf("git %s failed (exit %d)", action, exitErr.ExitCode())
			if combined != "" {
				msg += ":\n" + combined
			}
			r := errResult(msg)
			return "", &r, nil
		}
		// Failure to spawn a present binary is an infrastructure failure.
		return "", nil, fmt.Errorf("git: cannot execute %s: %w", action, err)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil, nil
}

// -- small helpers -------------------------------------------------------------

func okResult(content string) engine.ToolResult {
	return engine.ToolResult{Content: content, IsError: false}
}

func errResult(content string) engine.ToolResult {
	return engine.ToolResult{Content: content, IsError: true}
}

func firstLine(s string) string {
	return strings.SplitN(strings.TrimSpace(s), "\n", 2)[0]
}

// validRef rejects a model-supplied ref, remote, or branch name that git would
// parse as an option rather than a positional argument. A leading "-" is the
// entire attack surface for option injection (e.g. "--upload-pack=...",
// "--exec=..."), and no legitimate git ref name begins with one. Combined with
// the "--" separators on the argv, this keeps a crafted value from smuggling
// behaviour into a privileged git subcommand.
func validRef(ref string) error {
	if ref == "" {
		return errors.New("git: empty ref is not allowed")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("git: refusing ref %q: must not begin with '-'", ref)
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// Compile-time assurance the tool satisfies the engine contract.
var _ engine.Tool = (*Tool)(nil)
