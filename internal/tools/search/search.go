// SPDX-License-Identifier: Apache-2.0

// Package search provides a workspace-confined content (grep) and filename
// (glob) search tool.
package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/engine"
)

const (
	toolName        = "search"
	maxFileSize     = 4 * 1024 * 1024
	sniffLen        = 8 * 1024
	defaultGrepMax  = 100
	capGrepMax      = 1000
	defaultGlobMax  = 200
	capGlobMax      = 2000
	maxContextLines = 10
)

type Tool struct {
	root string
}

var _ engine.Tool = (*Tool)(nil)

func New(workspace string) (*Tool, error) {
	root, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("search: resolve workspace: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("search: resolve workspace symlinks: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("search: stat workspace: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("search: workspace is not a directory")
	}
	return &Tool{root: filepath.Clean(root)}, nil
}

func (t *Tool) Name() string { return toolName }

// Keywords declares this tool's capabilities for registry resolution and
// conflict detection (engine.Keyworder).
func (t *Tool) Keywords() []string { return []string{"grep", "glob", "find", "regex"} }

func (t *Tool) Description() string {
	return "Search file contents by regex (grep) or find files by name pattern (glob) inside the workspace. " +
		"Prefer this over shell grep/find. Hidden directories, binary files, and files over 4 MiB are skipped."
}

var schema = json.RawMessage(`{
  "type":"object","additionalProperties":false,"required":["op","pattern"],
  "properties":{
    "op":{"type":"string","enum":["grep","glob"]},
    "pattern":{"type":"string","description":"grep: Go regular expression matched per line. glob: path glob such as \"**/*.go\"; a pattern without a slash matches file names in any directory."},
    "path":{"type":"string","description":"grep: workspace-relative directory or file to search (default \".\")."},
    "glob":{"type":"string","description":"grep: filename filter such as \"*.go\"."},
    "context_lines":{"type":"integer","minimum":0,"maximum":10,"description":"grep: lines of context around each match (default 0)."},
    "max_results":{"type":"integer","minimum":1,"description":"grep: default 100, cap 1000. glob: default 200, cap 2000."},
    "case_insensitive":{"type":"boolean","description":"grep: case-insensitive matching."}
  }
}`)

func (t *Tool) Schema() json.RawMessage { return schema }

type args struct {
	Op              string `json:"op"`
	Pattern         string `json:"pattern"`
	Path            string `json:"path"`
	Glob            string `json:"glob"`
	ContextLines    int    `json:"context_lines"`
	MaxResults      int    `json:"max_results"`
	CaseInsensitive bool   `json:"case_insensitive"`
}

func (t *Tool) Classify(json.RawMessage) engine.RiskLevel {
	// Both ops only read the workspace.
	return engine.RiskLow
}

func (t *Tool) Execute(ctx context.Context, input json.RawMessage) (engine.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return engine.ToolResult{}, err
	}
	var a args
	if err := json.Unmarshal(input, &a); err != nil {
		return toolError("invalid arguments: %v", err), nil
	}
	if a.Pattern == "" {
		return toolError("pattern is required"), nil
	}
	switch a.Op {
	case "grep":
		return t.grep(ctx, a)
	case "glob":
		return t.glob(ctx, a)
	default:
		return toolError("unsupported op %q", a.Op), nil
	}
}

// errStopWalk is a sentinel to end a filepath.WalkDir early without error.
var errStopWalk = errors.New("stop walk")

func (t *Tool) grep(ctx context.Context, a args) (engine.ToolResult, error) {
	expr := a.Pattern
	if a.CaseInsensitive {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return toolError("invalid pattern: %v", err), nil
	}
	if a.ContextLines < 0 || a.ContextLines > maxContextLines {
		return toolError("context_lines must be between 0 and %d", maxContextLines), nil
	}
	if a.Glob != "" {
		if _, err := filepath.Match(a.Glob, "x"); err != nil {
			return toolError("invalid glob %q: %v", a.Glob, err), nil
		}
	}
	max := a.MaxResults
	if max <= 0 {
		max = defaultGrepMax
	}
	if max > capGrepMax {
		max = capGrepMax
	}
	start := a.Path
	if start == "" {
		start = "."
	}
	resolved, err := t.resolveExisting(start)
	if err != nil {
		return toolError("%v", err), nil
	}

	var b strings.Builder
	matches := 0
	truncated := false
	walkErr := filepath.WalkDir(resolved, func(p string, d fs.DirEntry, walkErr error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if walkErr != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if d.IsDir() {
			if p != resolved && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if a.Glob != "" {
			if ok, _ := filepath.Match(a.Glob, d.Name()); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFileSize {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || isBinary(data) {
			return nil
		}
		rel := t.display(p)
		lines := strings.Split(string(data), "\n")
		n := len(lines)
		if n > 0 && lines[n-1] == "" {
			n-- // a trailing newline does not start a new line
		}
		for i := 0; i < n; i++ {
			if !re.MatchString(lines[i]) {
				continue
			}
			if matches >= max {
				truncated = true
				return errStopWalk
			}
			if matches > 0 && a.ContextLines > 0 {
				b.WriteString("--\n")
			}
			lo, hi := i-a.ContextLines, i+a.ContextLines
			if lo < 0 {
				lo = 0
			}
			if hi > n-1 {
				hi = n - 1
			}
			for j := lo; j <= hi; j++ {
				mark := "-"
				if j == i {
					mark = ":"
				}
				fmt.Fprintf(&b, "%s:%d%s %s\n", rel, j+1, mark, lines[j])
			}
			matches++
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStopWalk) {
		return engine.ToolResult{}, walkErr // only context errors propagate
	}
	if matches == 0 {
		return engine.ToolResult{Content: "no matches"}, nil
	}
	content := strings.TrimRight(b.String(), "\n")
	if truncated {
		content += fmt.Sprintf("\n[truncated at %d matches; refine the pattern or raise max_results]", max)
	}
	return engine.ToolResult{Content: content}, nil
}

func (t *Tool) glob(ctx context.Context, a args) (engine.ToolResult, error) {
	max := a.MaxResults
	if max <= 0 {
		max = defaultGlobMax
	}
	if max > capGlobMax {
		max = capGlobMax
	}
	pat := filepath.ToSlash(a.Pattern)
	segs := strings.Split(pat, "/")
	for _, s := range segs {
		if s == "**" {
			continue
		}
		if _, err := path.Match(s, "x"); err != nil {
			return toolError("invalid pattern %q: %v", a.Pattern, err), nil
		}
	}
	baseOnly := !strings.Contains(pat, "/")

	type hit struct {
		rel string
		mod time.Time
	}
	var hits []hit
	walkErr := filepath.WalkDir(t.root, func(p string, d fs.DirEntry, walkErr error) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if p != t.root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(t.root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		var ok bool
		if baseOnly {
			ok, _ = path.Match(pat, path.Base(rel))
		} else {
			ok = matchSegments(segs, strings.Split(rel, "/"))
		}
		if !ok {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		hits = append(hits, hit{rel: rel, mod: info.ModTime()})
		return nil
	})
	if walkErr != nil {
		return engine.ToolResult{}, walkErr // only context errors propagate
	}
	if len(hits) == 0 {
		return engine.ToolResult{Content: "no files match"}, nil
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].mod.After(hits[j].mod) })
	truncated := len(hits) > max
	if truncated {
		hits = hits[:max]
	}
	var b strings.Builder
	for _, h := range hits {
		b.WriteString(h.rel)
		b.WriteByte('\n')
	}
	content := strings.TrimRight(b.String(), "\n")
	if truncated {
		content += fmt.Sprintf("\n[truncated at %d files; refine the pattern or raise max_results]", max)
	}
	return engine.ToolResult{Content: content}, nil
}

// matchSegments matches slash-split path segments against pattern segments,
// where "**" matches zero or more whole segments (filepath.Match has no "**").
func matchSegments(pattern, segs []string) bool {
	if len(pattern) == 0 {
		return len(segs) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if matchSegments(pattern[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	if ok, err := path.Match(pattern[0], segs[0]); err != nil || !ok {
		return false
	}
	return matchSegments(pattern[1:], segs[1:])
}

// isBinary reports whether data looks like binary content: a NUL byte within
// the first 8 KiB.
func isBinary(data []byte) bool {
	sniff := data
	if len(sniff) > sniffLen {
		sniff = sniff[:sniffLen]
	}
	return bytes.IndexByte(sniff, 0) >= 0
}

// display renders an absolute path workspace-relative with forward slashes.
func (t *Tool) display(p string) string {
	rel, err := filepath.Rel(t.root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(rel)
}

// Path confinement mirrors internal/tools/fs: lexical join, then symlink
// resolution, then a within-workspace check.

func (t *Tool) resolveExisting(name string) (string, error) {
	candidate := name
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(t.root, candidate)
	}
	candidate = filepath.Clean(candidate)
	if !within(t.root, candidate) {
		return "", fmt.Errorf("path %q escapes the workspace", name)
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

func within(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func toolError(format string, values ...any) engine.ToolResult {
	return engine.ToolResult{Content: fmt.Sprintf(format, values...), IsError: true}
}
