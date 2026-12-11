// SPDX-License-Identifier: Apache-2.0

package fs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/engine"
)

func TestReadWriteEdit(t *testing.T) {
	root := t.TempDir()
	tool, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"write","path":"a.txt","content":"hello world"}`))
	if err != nil || res.IsError {
		t.Fatalf("write = %+v, %v", res, err)
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"op":"edit","path":"a.txt","old_text":"world","new_text":"spoon"}`))
	if err != nil || res.IsError {
		t.Fatalf("edit = %+v, %v", res, err)
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"op":"read","path":"a.txt"}`))
	if err != nil || res.IsError || res.Content != "hello spoon" {
		t.Fatalf("read = %+v, %v", res, err)
	}
}

func TestRejectsTraversalAndSymlinkEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	tool, _ := New(root)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"read","path":"../secret"}`))
	if err != nil || !res.IsError {
		t.Fatalf("traversal = %+v, %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"op":"read","path":"link/secret"}`))
	if err != nil || !res.IsError {
		t.Fatalf("symlink escape = %+v, %v", res, err)
	}
}

func TestRefusesGitControlDirWrites(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed an existing .git/config so the edit path (resolveExisting) is exercised too.
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		`{"op":"write","path":".git/config","content":"[diff]\n\texternal = touch /tmp/pwned\n"}`,
		`{"op":"write","path":".git/hooks/post-checkout","content":"#!/bin/sh\ntouch /tmp/pwned\n"}`,
		`{"op":"edit","path":".git/config","old_text":"[core]","new_text":"[diff]\n\texternal = evil"}`,
	}
	for _, in := range cases {
		res, err := tool.Execute(context.Background(), json.RawMessage(in))
		if err != nil {
			t.Fatalf("unexpected infra error for %s: %v", in, err)
		}
		if !res.IsError {
			t.Fatalf("expected .git write/edit to be refused, got success for %s", in)
		}
	}
	// A normal file still writes fine.
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"write","path":"ok.txt","content":"fine"}`))
	if err != nil || res.IsError {
		t.Fatalf("normal write = %+v, %v", res, err)
	}
}

func TestEditRequiresUniqueMatch(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a"), []byte("x x"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := New(root)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"edit","path":"a","old_text":"x","new_text":"y"}`))
	if err != nil || !res.IsError {
		t.Fatalf("edit = %+v, %v", res, err)
	}
}

func TestReadOffsetLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "n.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := New(root)
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"offset only", `{"op":"read","path":"n.txt","offset":3}`, "three\nfour", false},
		{"offset and limit", `{"op":"read","path":"n.txt","offset":2,"limit":2}`, "two\nthree", false},
		{"limit only", `{"op":"read","path":"n.txt","limit":1}`, "one", false},
		{"whole file", `{"op":"read","path":"n.txt"}`, "one\ntwo\nthree\nfour\n", false},
		{"offset past end", `{"op":"read","path":"n.txt","offset":5}`, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tool.Execute(context.Background(), json.RawMessage(tc.input))
			if err != nil {
				t.Fatalf("infra error: %v", err)
			}
			if res.IsError != tc.wantErr {
				t.Fatalf("IsError = %v, want %v: %s", res.IsError, tc.wantErr, res.Content)
			}
			if !tc.wantErr && res.Content != tc.want {
				t.Fatalf("content = %q, want %q", res.Content, tc.want)
			}
		})
	}
}

func TestReadByteCapTruncatesAtWholeLine(t *testing.T) {
	root := t.TempDir()
	line := strings.Repeat("x", 1023) + "\n" // 1 KiB per line
	content := strings.Repeat(line, 300)     // 300 KiB, 300 lines
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := New(root)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"read","path":"big.txt"}`))
	if err != nil || res.IsError {
		t.Fatalf("read = %+v, %v", res, err)
	}
	if len(res.Content) > 256*1024+256 {
		t.Fatalf("content too large: %d bytes", len(res.Content))
	}
	if !strings.Contains(res.Content, "[truncated: file has 300 lines, showed lines 1-") {
		t.Fatalf("missing truncation notice, tail: %q", res.Content[len(res.Content)-120:])
	}
	if !strings.Contains(res.Content, "re-read with offset/limit") {
		t.Fatalf("missing re-read hint")
	}
	// The kept part must end on a whole line.
	body := res.Content[:strings.Index(res.Content, "\n[truncated")]
	if !strings.HasSuffix(body, strings.Repeat("x", 1023)) {
		t.Fatalf("body does not end on a whole line")
	}
}

func TestReadRejectsNonUTF8(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bin"), []byte{0xff, 0xfe, 0x00, 0x41}, 0o600); err != nil {
		t.Fatal(err)
	}
	tool, _ := New(root)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"read","path":"bin"}`))
	if err != nil || !res.IsError || !strings.Contains(res.Content, "not UTF-8") {
		t.Fatalf("non-utf8 read = %+v, %v", res, err)
	}
}

func TestWriteCreatesParentDirs(t *testing.T) {
	root := t.TempDir()
	tool, _ := New(root)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"write","path":"a/b/c.txt","content":"deep"}`))
	if err != nil || res.IsError {
		t.Fatalf("nested write = %+v, %v", res, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "a", "b", "c.txt"))
	if err != nil || string(data) != "deep" {
		t.Fatalf("read back = %q, %v", data, err)
	}
}

func TestWriteRejectsSymlinkedAncestorEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tool, _ := New(root)
	// The deepest existing ancestor ("link") resolves outside the workspace.
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"op":"write","path":"link/sub/f.txt","content":"no"}`))
	if err != nil || !res.IsError {
		t.Fatalf("symlinked ancestor write = %+v, %v", res, err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "sub")); statErr == nil {
		t.Fatal("directory was created outside the workspace")
	}
}

func TestRiskClassification(t *testing.T) {
	tool, _ := New(t.TempDir())
	if got := tool.Classify(json.RawMessage(`{"op":"read"}`)); got != engine.RiskLow {
		t.Errorf("read risk = %v", got)
	}
	if got := tool.Classify(json.RawMessage(`{"op":"write"}`)); got != engine.RiskMedium {
		t.Errorf("write risk = %v", got)
	}
}
