// SPDX-License-Identifier: Apache-2.0

// Package testtool implements the repository test-runner tool.
package testtool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/tools/sandbox"
)

const (
	toolName       = "test"
	defaultTimeout = 5 * time.Minute
	maxOutput      = 2 * 1024 * 1024
)

type Tool struct{ root string }

var _ engine.Tool = (*Tool)(nil)

func New(workspace string) (*Tool, error) {
	root, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("test: resolve workspace: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("test: resolve workspace symlinks: %w", err)
	}
	return &Tool{root: filepath.Clean(root)}, nil
}

func (t *Tool) Name() string { return toolName }

// Keywords declares this tool's capabilities for registry resolution and
// conflict detection (engine.Keyworder).
func (t *Tool) Keywords() []string { return []string{"test", "pytest", "cargo", "runner"} }
func (t *Tool) Description() string {
	return "Detect and run the repository's Go, Python, Node, or Rust test suite. " +
		"An explicit ecosystem may be supplied; extra arguments are passed directly without a shell."
}

var schema = json.RawMessage(`{
  "type":"object","additionalProperties":false,
  "properties":{
    "ecosystem":{"type":"string","enum":["auto","go","python","node","rust"],"default":"auto"},
    "args":{"type":"array","items":{"type":"string"},"description":"Optional arguments appended to the selected test command."},
    "timeout_seconds":{"type":"integer","minimum":1,"maximum":1800}
  }
}`)

func (t *Tool) Schema() json.RawMessage { return schema }
func (t *Tool) Classify(json.RawMessage) engine.RiskLevel {
	// Repository tests execute project-controlled code and may have side effects.
	return engine.RiskHigh
}

type args struct {
	Ecosystem     string   `json:"ecosystem"`
	Args          []string `json:"args"`
	TimeoutSecond int      `json:"timeout_seconds"`
}

type command struct {
	ecosystem string
	name      string
	args      []string
}

func (t *Tool) Execute(ctx context.Context, input json.RawMessage) (engine.ToolResult, error) {
	var a args
	if len(input) > 0 {
		if err := json.Unmarshal(input, &a); err != nil {
			return resultError("invalid arguments: %v", err), nil
		}
	}
	selected, err := t.selectCommand(a.Ecosystem)
	if err != nil {
		return resultError("%v", err), nil
	}
	selected.args = append(selected.args, a.Args...)
	timeout := defaultTimeout
	if a.TimeoutSecond > 0 {
		timeout = time.Duration(a.TimeoutSecond) * time.Second
	}
	if timeout > 30*time.Minute {
		return resultError("timeout_seconds may not exceed 1800"), nil
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, selected.name, selected.args...)
	cmd.Dir = t.root
	cmd.Env = sandbox.Env()
	output := &limitedBuffer{limit: maxOutput}
	cmd.Stdout, cmd.Stderr = output, output
	err = cmd.Run()
	if ctx.Err() != nil {
		// The caller's context ended: infrastructure, halt the run.
		return engine.ToolResult{}, ctx.Err()
	}
	header := fmt.Sprintf("[%s: %s]", selected.ecosystem, displayCommand(selected.name, selected.args))
	content := header
	if output.Len() > 0 {
		content += "\n" + output.String()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		// The per-run timeout fired: model-visible so the run continues.
		content += fmt.Sprintf("\n[command timed out after %ds; partial output above — retry with a larger timeout_seconds if needed]", int(timeout.Seconds()))
		return engine.ToolResult{Content: content, IsError: true}, nil
	}
	if err == nil {
		return engine.ToolResult{Content: content}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return engine.ToolResult{Content: fmt.Sprintf("%s\n[exit code %d]", content, exitErr.ExitCode()), IsError: true}, nil
	}
	return engine.ToolResult{}, fmt.Errorf("test: start %s: %w", selected.name, err)
}

func (t *Tool) selectCommand(requested string) (command, error) {
	ecosystem := strings.ToLower(strings.TrimSpace(requested))
	if ecosystem == "" || ecosystem == "auto" {
		var err error
		ecosystem, err = detect(t.root)
		if err != nil {
			return command{}, err
		}
	}
	var c command
	switch ecosystem {
	case "go":
		c = command{ecosystem: ecosystem, name: "go", args: []string{"test", "./..."}}
	case "python":
		name, err := pythonInterpreter()
		if err != nil {
			return command{}, err
		}
		c = command{ecosystem: ecosystem, name: name, args: []string{"-m", "pytest"}}
	case "node":
		switch {
		case exists(filepath.Join(t.root, "pnpm-lock.yaml")):
			c = command{ecosystem: ecosystem, name: "pnpm", args: []string{"test", "--"}}
		case exists(filepath.Join(t.root, "yarn.lock")):
			c = command{ecosystem: ecosystem, name: "yarn", args: []string{"test"}}
		default:
			c = command{ecosystem: ecosystem, name: "npm", args: []string{"test", "--"}}
		}
	case "rust":
		c = command{ecosystem: ecosystem, name: "cargo", args: []string{"test"}}
	default:
		return command{}, fmt.Errorf("unsupported ecosystem %q", requested)
	}
	if _, err := exec.LookPath(c.name); err != nil {
		return command{}, fmt.Errorf("%s test runner %q was not found on PATH", ecosystem, c.name)
	}
	return c, nil
}

// pythonInterpreter picks the first available interpreter. Unix installs
// commonly ship only "python3"; Windows commonly ships only "python".
func pythonInterpreter() (string, error) {
	candidates := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		candidates = []string{"python", "python3"}
	}
	for _, name := range candidates {
		if _, err := exec.LookPath(name); err == nil {
			return name, nil
		}
	}
	return "", errors.New("python test runner was not found on PATH (tried python3, python)")
}

func detect(root string) (string, error) {
	switch {
	case exists(filepath.Join(root, "go.mod")):
		return "go", nil
	case exists(filepath.Join(root, "pyproject.toml")), exists(filepath.Join(root, "pytest.ini")), exists(filepath.Join(root, "setup.cfg")):
		return "python", nil
	case exists(filepath.Join(root, "package.json")):
		return "node", nil
	case exists(filepath.Join(root, "Cargo.toml")):
		return "rust", nil
	default:
		return "", errors.New("could not detect a supported test ecosystem (go.mod, pyproject.toml/pytest.ini/setup.cfg, package.json, or Cargo.toml)")
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func displayCommand(name string, args []string) string {
	parts := append([]string{name}, args...)
	for i, part := range parts {
		if strings.ContainsAny(part, " \t\"") {
			parts[i] = fmt.Sprintf("%q", part)
		}
	}
	return strings.Join(parts, " ")
}

// limitedBuffer keeps the first half and the last half of its byte budget:
// test failures print at the end of long output, so the tail must survive.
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

func resultError(format string, values ...any) engine.ToolResult {
	return engine.ToolResult{Content: fmt.Sprintf(format, values...), IsError: true}
}
