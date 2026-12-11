// SPDX-License-Identifier: Apache-2.0

// Package fs provides a workspace-confined filesystem tool.
package fs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hordruma/spoon/internal/engine"
)

const (
	toolName = "fs"
	// readByteCap bounds a single read's returned content so huge files cannot
	// blow the model context; the model re-reads with offset/limit instead.
	readByteCap = 256 * 1024
)

type Tool struct {
	root string
}

var _ engine.Tool = (*Tool)(nil)

func New(workspace string) (*Tool, error) {
	root, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("fs: resolve workspace: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("fs: resolve workspace symlinks: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("fs: stat workspace: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("fs: workspace is not a directory")
	}
	return &Tool{root: filepath.Clean(root)}, nil
}

func (t *Tool) Name() string { return toolName }

// Keywords declares this tool's capabilities for registry resolution and
// conflict detection (engine.Keyworder).
func (t *Tool) Keywords() []string { return []string{"file", "read", "write", "edit"} }

func (t *Tool) Description() string {
	return "Read, write, or edit a UTF-8 text file inside the workspace. " +
		"Reads accept an optional offset/limit line window and cap output at 256 KiB per call; " +
		"writes create missing parent directories and create or replace the file atomically; " +
		"edits replace an exact text fragment."
}

var schema = json.RawMessage(`{
  "type":"object","additionalProperties":false,"required":["op","path"],
  "properties":{
    "op":{"type":"string","enum":["read","write","edit"]},
    "path":{"type":"string","description":"Workspace-relative file path."},
    "offset":{"type":"integer","minimum":1,"description":"read: 1-based line to start from."},
    "limit":{"type":"integer","minimum":1,"description":"read: maximum number of lines to return."},
    "content":{"type":"string","description":"write: complete new file content."},
    "old_text":{"type":"string","description":"edit: exact text to replace."},
    "new_text":{"type":"string","description":"edit: replacement text."},
    "replace_all":{"type":"boolean","description":"edit: replace every occurrence; otherwise old_text must occur exactly once."}
  }
}`)

func (t *Tool) Schema() json.RawMessage { return schema }

type args struct {
	Op         string `json:"op"`
	Path       string `json:"path"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
	Content    string `json:"content"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all"`
}

func (t *Tool) Classify(input json.RawMessage) engine.RiskLevel {
	var a args
	if json.Unmarshal(input, &a) != nil {
		return engine.RiskMedium
	}
	if a.Op == "read" {
		return engine.RiskLow
	}
	return engine.RiskMedium
}

func (t *Tool) Execute(ctx context.Context, input json.RawMessage) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	var a args
	if err := json.Unmarshal(input, &a); err != nil {
		return toolError("invalid arguments: %v", err), nil
	}
	if a.Path == "" {
		return toolError("path is required"), nil
	}

	switch a.Op {
	case "read":
		if a.Offset < 0 || a.Limit < 0 {
			return toolError("offset and limit must be >= 1"), nil
		}
		path, err := t.resolveExisting(a.Path)
		if err != nil {
			return toolError("%v", err), nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return toolError("read %q: %v", a.Path, err), nil
		}
		if !utf8.Valid(data) {
			return toolError("%s is not UTF-8 text; refusing to return binary content", a.Path), nil
		}
		return readWindow(a.Path, string(data), a.Offset, a.Limit), nil
	case "write":
		path, err := t.resolveWrite(a.Path)
		if err != nil {
			return toolError("%v", err), nil
		}
		if t.isControlPath(path) {
			return toolError("refusing to write inside a .git control directory: %s", a.Path), nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return toolError("create parent directories for %q: %v", a.Path, err), nil
		}
		if err := atomicWrite(path, []byte(a.Content), 0o644); err != nil {
			return toolError("write %q: %v", a.Path, err), nil
		}
		return engine.ToolResult{Content: fmt.Sprintf("wrote %d bytes to %s", len(a.Content), a.Path)}, nil
	case "edit":
		if a.OldText == "" {
			return toolError("old_text is required for edit"), nil
		}
		path, err := t.resolveExisting(a.Path)
		if err != nil {
			return toolError("%v", err), nil
		}
		if t.isControlPath(path) {
			return toolError("refusing to edit inside a .git control directory: %s", a.Path), nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return toolError("read %q: %v", a.Path, err), nil
		}
		count := strings.Count(string(data), a.OldText)
		if count == 0 {
			return toolError("old_text was not found in %s", a.Path), nil
		}
		if !a.ReplaceAll && count != 1 {
			return toolError("old_text occurs %d times in %s; make it unique or set replace_all", count, a.Path), nil
		}
		n := 1
		if a.ReplaceAll {
			n = -1
		}
		updated := strings.Replace(string(data), a.OldText, a.NewText, n)
		mode := os.FileMode(0o644)
		if info, statErr := os.Stat(path); statErr == nil {
			mode = info.Mode().Perm()
		}
		if err := atomicWrite(path, []byte(updated), mode); err != nil {
			return toolError("edit %q: %v", a.Path, err), nil
		}
		return engine.ToolResult{Content: fmt.Sprintf("replaced %d occurrence(s) in %s", countForResult(count, a.ReplaceAll), a.Path)}, nil
	default:
		return toolError("unsupported op %q", a.Op), nil
	}
}

func countForResult(count int, all bool) int {
	if all {
		return count
	}
	return 1
}

// readWindow applies the 1-based offset/limit line window and the byte cap,
// truncating at a whole-line boundary with a model-actionable notice.
func readWindow(name, content string, offset, limit int) engine.ToolResult {
	// An unwindowed read under the cap returns the file byte-for-byte.
	if offset <= 1 && limit == 0 && len(content) <= readByteCap {
		return engine.ToolResult{Content: content}
	}
	lines := strings.Split(content, "\n")
	total := len(lines)
	if total > 0 && lines[total-1] == "" {
		total-- // a trailing newline does not start a new line
	}
	if total == 0 {
		return engine.ToolResult{Content: ""}
	}
	if offset == 0 {
		offset = 1
	}
	if offset > total {
		return toolError("offset %d is beyond the end of %s (%d lines)", offset, name, total)
	}
	end := total
	if limit > 0 && offset-1+limit < total {
		end = offset - 1 + limit
	}
	selected := lines[offset-1 : end]

	size, shown := 0, 0
	for _, line := range selected {
		add := len(line)
		if shown > 0 {
			add++ // joining newline
		}
		if size+add > readByteCap {
			break
		}
		size += add
		shown++
	}
	var out string
	capped := shown < len(selected)
	if shown == 0 {
		// A single line larger than the cap: return its valid-UTF-8 prefix.
		out = selected[0][:readByteCap]
		for len(out) > 0 && !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
		shown = 1
	} else {
		out = strings.Join(selected[:shown], "\n")
	}
	if capped {
		out += fmt.Sprintf("\n[truncated: file has %d lines, showed lines %d-%d; re-read with offset/limit to see more]",
			total, offset, offset-1+shown)
	}
	return engine.ToolResult{Content: out}
}

func (t *Tool) resolveExisting(name string) (string, error) {
	candidate, err := t.lexicalPath(name)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", name, err)
	}
	if !within(t.root, resolved) {
		return "", fmt.Errorf("path %q escapes the workspace", name)
	}
	return resolved, nil
}

// resolveWrite resolves name for creation, allowing missing parent
// directories: the deepest existing ancestor is resolved through symlinks and
// checked against the workspace, then the missing tail is re-joined onto it.
// Nothing is created here — the caller runs its control-path check first, so a
// refused write leaves no directories behind.
func (t *Tool) resolveWrite(name string) (string, error) {
	candidate, err := t.lexicalPath(name)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(candidate)
	var missing []string
	for {
		if _, statErr := os.Stat(dir); statErr == nil {
			break
		}
		missing = append(missing, filepath.Base(dir))
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("resolve parent of %q: no existing ancestor", name)
		}
		dir = parent
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve parent of %q: %w", name, err)
	}
	if !within(t.root, resolved) {
		return "", fmt.Errorf("path %q escapes the workspace", name)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, missing[i])
	}
	return filepath.Join(resolved, filepath.Base(candidate)), nil
}

func (t *Tool) lexicalPath(name string) (string, error) {
	candidate := name
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(t.root, candidate)
	}
	candidate = filepath.Clean(candidate)
	if !within(t.root, candidate) {
		return "", fmt.Errorf("path %q escapes the workspace", name)
	}
	return candidate, nil
}

// isControlPath reports whether resolved lies inside a Git control directory
// (any ".git" path component) under the workspace root. Writing there — for
// example a diff.external or core.fsmonitor command in .git/config, or a file
// under .git/hooks — grants code execution on the next, otherwise low-risk git
// operation, bypassing the confirmation gate entirely. Such mutations are
// refused even though the path is nominally inside the workspace. It fails
// closed: an unexpected relative-path error is treated as a control path.
func (t *Tool) isControlPath(resolved string) bool {
	rel, err := filepath.Rel(t.root, resolved)
	if err != nil {
		return true
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == ".git" {
			return true
		}
	}
	return false
}

func within(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".spoon-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil && errors.Is(err, os.ErrExist) {
		return err
	}
	return err
}

func toolError(format string, values ...any) engine.ToolResult {
	return engine.ToolResult{Content: fmt.Sprintf(format, values...), IsError: true}
}
