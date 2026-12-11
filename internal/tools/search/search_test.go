// SPDX-License-Identifier: Apache-2.0

package search

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/engine"
)

func newTool(t *testing.T) (*Tool, string) {
	t.Helper()
	root := t.TempDir()
	tool, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return tool, root
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func call(t *testing.T, tool *Tool, a map[string]any) engine.ToolResult {
	t.Helper()
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("Execute returned infra error: %v", err)
	}
	return res
}

func TestGrep(t *testing.T) {
	tool, root := newTool(t)
	write(t, root, "a.go", "package a\n\nfunc Alpha() {}\n")
	write(t, root, "sub/b.go", "package b\n\nfunc Beta() {}\nfunc alphaHelper() {}\n")
	write(t, root, "sub/c.txt", "alpha in text\n")
	write(t, root, ".hidden/d.go", "func Alpha() {}\n")
	write(t, root, "bin.dat", "alpha\x00binary")
	big := strings.Repeat("x", 4*1024*1024+1)
	write(t, root, "big.txt", big+"\nalpha\n")

	tests := []struct {
		name        string
		args        map[string]any
		wantErr     bool
		contains    []string
		notContains []string
	}{
		{
			name:        "basic match with path and line number",
			args:        map[string]any{"op": "grep", "pattern": "func Alpha"},
			contains:    []string{"a.go:3: func Alpha() {}"},
			notContains: []string{".hidden", "bin.dat", "big.txt"},
		},
		{
			name:        "glob filter restricts files",
			args:        map[string]any{"op": "grep", "pattern": "alpha", "glob": "*.txt"},
			contains:    []string{"sub/c.txt:1: alpha in text"},
			notContains: []string{"b.go"},
		},
		{
			name:     "case insensitive",
			args:     map[string]any{"op": "grep", "pattern": "ALPHA", "case_insensitive": true, "glob": "*.go"},
			contains: []string{"a.go:3", "sub/b.go:4"},
		},
		{
			name:        "path scopes the walk",
			args:        map[string]any{"op": "grep", "pattern": "func", "path": "sub"},
			contains:    []string{"sub/b.go:3: func Beta() {}"},
			notContains: []string{"a.go:3"},
		},
		{
			name:     "context lines",
			args:     map[string]any{"op": "grep", "pattern": "Beta", "context_lines": 1},
			contains: []string{"sub/b.go:2- ", "sub/b.go:3: func Beta() {}", "sub/b.go:4- func alphaHelper() {}"},
		},
		{
			name:     "max_results truncates",
			args:     map[string]any{"op": "grep", "pattern": "func", "max_results": 1, "glob": "*.go"},
			contains: []string{"[truncated at 1 matches"},
		},
		{
			name:     "no matches",
			args:     map[string]any{"op": "grep", "pattern": "zzz_nothing"},
			contains: []string{"no matches"},
		},
		{
			name:    "invalid regexp",
			args:    map[string]any{"op": "grep", "pattern": "("},
			wantErr: true,
		},
		{
			name:    "escaping path rejected",
			args:    map[string]any{"op": "grep", "pattern": "x", "path": ".."},
			wantErr: true,
		},
		{
			name:    "context_lines out of range",
			args:    map[string]any{"op": "grep", "pattern": "x", "context_lines": 11},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := call(t, tool, tc.args)
			if res.IsError != tc.wantErr {
				t.Fatalf("IsError = %v, want %v: %s", res.IsError, tc.wantErr, res.Content)
			}
			for _, want := range tc.contains {
				if !strings.Contains(res.Content, want) {
					t.Errorf("missing %q in:\n%s", want, res.Content)
				}
			}
			for _, not := range tc.notContains {
				if strings.Contains(res.Content, not) {
					t.Errorf("unexpected %q in:\n%s", not, res.Content)
				}
			}
		})
	}
}

func TestGlobSortsByModTime(t *testing.T) {
	tool, root := newTool(t)
	write(t, root, "old.go", "package a\n")
	write(t, root, "sub/mid.go", "package b\n")
	write(t, root, "sub/deep/new.go", "package c\n")
	write(t, root, "other.txt", "text\n")
	base := time.Now().Add(-time.Hour)
	for i, name := range []string{"old.go", "sub/mid.go", "sub/deep/new.go"} {
		when := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(filepath.Join(root, name), when, when); err != nil {
			t.Fatal(err)
		}
	}

	res := call(t, tool, map[string]any{"op": "glob", "pattern": "**/*.go"})
	if res.IsError {
		t.Fatalf("glob errored: %s", res.Content)
	}
	got := strings.Split(res.Content, "\n")
	want := []string{"sub/deep/new.go", "sub/mid.go", "old.go"}
	if len(got) != len(want) {
		t.Fatalf("got %d paths %v, want %v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestGlobPatterns(t *testing.T) {
	tool, root := newTool(t)
	write(t, root, "main.go", "package main\n")
	write(t, root, "sub/util.go", "package sub\n")
	write(t, root, "sub/notes.txt", "n\n")
	write(t, root, ".cache/skip.go", "package skip\n")

	tests := []struct {
		name        string
		args        map[string]any
		contains    []string
		notContains []string
	}{
		{
			name:        "double star matches all depths",
			args:        map[string]any{"op": "glob", "pattern": "**/*.go"},
			contains:    []string{"main.go", "sub/util.go"},
			notContains: []string{".cache", "notes.txt"},
		},
		{
			name:        "bare pattern matches basenames anywhere",
			args:        map[string]any{"op": "glob", "pattern": "*.go"},
			contains:    []string{"main.go", "sub/util.go"},
			notContains: []string{"notes.txt"},
		},
		{
			name:        "segment pattern is anchored",
			args:        map[string]any{"op": "glob", "pattern": "sub/*.go"},
			contains:    []string{"sub/util.go"},
			notContains: []string{"main.go"},
		},
		{
			name:     "truncation notice",
			args:     map[string]any{"op": "glob", "pattern": "**/*.go", "max_results": 1},
			contains: []string{"[truncated at 1 files"},
		},
		{
			name:     "no match",
			args:     map[string]any{"op": "glob", "pattern": "**/*.rs"},
			contains: []string{"no files match"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := call(t, tool, tc.args)
			if res.IsError {
				t.Fatalf("glob errored: %s", res.Content)
			}
			for _, want := range tc.contains {
				if !strings.Contains(res.Content, want) {
					t.Errorf("missing %q in:\n%s", want, res.Content)
				}
			}
			for _, not := range tc.notContains {
				if strings.Contains(res.Content, not) {
					t.Errorf("unexpected %q in:\n%s", not, res.Content)
				}
			}
		})
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	tool, root := newTool(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	res := call(t, tool, map[string]any{"op": "grep", "pattern": "alpha", "path": "link"})
	if !res.IsError {
		t.Fatalf("symlink escape = %+v", res)
	}
}

func TestClassifyIsLow(t *testing.T) {
	tool, _ := newTool(t)
	if got := tool.Classify(json.RawMessage(`{"op":"grep","pattern":"x"}`)); got != engine.RiskLow {
		t.Errorf("grep risk = %v", got)
	}
	if got := tool.Classify(nil); got != engine.RiskLow {
		t.Errorf("nil risk = %v", got)
	}
}

func TestSchemaIsValidJSON(t *testing.T) {
	var v any
	if err := json.Unmarshal((&Tool{}).Schema(), &v); err != nil {
		t.Fatalf("Schema is not valid JSON: %v", err)
	}
}

func TestUnknownOpAndMissingPattern(t *testing.T) {
	tool, _ := newTool(t)
	if res := call(t, tool, map[string]any{"op": "find", "pattern": "x"}); !res.IsError {
		t.Fatalf("unknown op = %+v", res)
	}
	if res := call(t, tool, map[string]any{"op": "grep"}); !res.IsError {
		t.Fatalf("missing pattern = %+v", res)
	}
}
