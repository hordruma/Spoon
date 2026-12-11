// SPDX-License-Identifier: Apache-2.0

// Package shell provides a context-cancellable, workspace-rooted shell tool.
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/tools/sandbox"
)

const (
	toolName       = "shell"
	defaultTimeout = 60 * time.Second
	maxOutput      = 1024 * 1024
)

type Tool struct{ root string }

var _ engine.Tool = (*Tool)(nil)

func New(workspace string) (*Tool, error) {
	root, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("shell: resolve workspace: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("shell: resolve workspace symlinks: %w", err)
	}
	return &Tool{root: filepath.Clean(root)}, nil
}

func (t *Tool) Name() string { return toolName }

// Keywords declares this tool's capabilities for registry resolution and
// conflict detection (engine.Keyworder).
func (t *Tool) Keywords() []string { return []string{"shell", "command", "exec", "bash"} }
func (t *Tool) Description() string {
	return "Run one command in the workspace using the platform shell. Returns combined stdout/stderr and the exit code; commands are never retried."
}

var schema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["command"],"properties":{"command":{"type":"string"},"cwd":{"type":"string","description":"Optional workspace-relative working directory."},"timeout_seconds":{"type":"integer","minimum":1,"maximum":600}}}`)

func (t *Tool) Schema() json.RawMessage { return schema }

type args struct {
	Command        string `json:"command"`
	CWD            string `json:"cwd"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (t *Tool) Classify(input json.RawMessage) engine.RiskLevel {
	var a args
	if json.Unmarshal(input, &a) != nil {
		return engine.RiskHigh
	}
	lower := strings.ToLower(a.Command)
	destructive := []string{"rm -rf", "remove-item -recurse", "del /s", "rmdir /s", "git reset --hard", "git clean -fd", "git push --force", "drop table", "format ", "shutdown ", "stop-computer"}
	for _, marker := range destructive {
		if strings.Contains(lower, marker) {
			return engine.RiskDestructive
		}
	}
	return engine.RiskHigh
}

func (t *Tool) Execute(ctx context.Context, input json.RawMessage) (engine.ToolResult, error) {
	var a args
	if err := json.Unmarshal(input, &a); err != nil {
		return shellError("invalid arguments: %v", err), nil
	}
	if strings.TrimSpace(a.Command) == "" {
		return shellError("command is required"), nil
	}
	dir, err := t.resolveDir(a.CWD)
	if err != nil {
		return shellError("%v", err), nil
	}
	timeout := defaultTimeout
	if a.TimeoutSeconds > 0 {
		timeout = time.Duration(a.TimeoutSeconds) * time.Second
	}
	if timeout > 10*time.Minute {
		return shellError("timeout_seconds may not exceed 600"), nil
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", a.Command)
	} else {
		cmd = exec.CommandContext(runCtx, "/bin/sh", "-c", a.Command)
	}
	cmd.Dir = dir
	cmd.Env = sandbox.Env()
	buffer := &limitedBuffer{limit: maxOutput}
	cmd.Stdout, cmd.Stderr = buffer, buffer
	err = cmd.Run()
	if ctx.Err() != nil {
		// The caller's context ended: infrastructure, halt the run.
		return engine.ToolResult{}, ctx.Err()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		// The per-command timeout fired: model-visible so the run continues.
		return engine.ToolResult{
			Content: buffer.String() + fmt.Sprintf("\n[command timed out after %ds; partial output above — retry with a larger timeout_seconds if needed]", int(timeout.Seconds())),
			IsError: true,
		}, nil
	}
	content := buffer.String()
	if err == nil {
		return engine.ToolResult{Content: content}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return engine.ToolResult{Content: fmt.Sprintf("%s\n[exit code %d]", content, exitErr.ExitCode()), IsError: true}, nil
	}
	return engine.ToolResult{}, fmt.Errorf("shell: start command: %w", err)
}

func (t *Tool) resolveDir(name string) (string, error) {
	if name == "" {
		return t.root, nil
	}
	candidate := name
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(t.root, candidate)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(candidate))
	if err != nil {
		return "", fmt.Errorf("resolve cwd %q: %w", name, err)
	}
	rel, err := filepath.Rel(t.root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("cwd %q escapes the workspace", name)
	}
	return resolved, nil
}

// limitedBuffer keeps the first half and the last half of its byte budget:
// failures often print at the end of long output, so the tail must survive.
type limitedBuffer struct {
	limit int
	head  []byte
	tail  []byte
	total int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.total += n
	headCap := b.limit / 2
	if len(b.head) < headCap {
		take := headCap - len(b.head)
		if take > len(p) {
			take = len(p)
		}
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	tailCap := b.limit - headCap
	if len(p) >= tailCap {
		b.tail = append(b.tail[:0], p[len(p)-tailCap:]...)
		return n, nil
	}
	if overflow := len(b.tail) + len(p) - tailCap; overflow > 0 {
		copy(b.tail, b.tail[overflow:])
		b.tail = b.tail[:len(b.tail)-overflow]
	}
	b.tail = append(b.tail, p...)
	return n, nil
}

func (b *limitedBuffer) Len() int { return b.total }

func (b *limitedBuffer) String() string {
	if b.total <= b.limit {
		return string(b.head) + string(b.tail)
	}
	return string(b.head) + "\n[... output truncated in the middle ...]\n" + string(b.tail)
}

func shellError(format string, values ...any) engine.ToolResult {
	return engine.ToolResult{Content: fmt.Sprintf(format, values...), IsError: true}
}
