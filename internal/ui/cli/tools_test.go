// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestToolsCmdListsRegistryWithoutConflicts(t *testing.T) {
	cmd := newToolsCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"-w", t.TempDir()})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, name := range []string{"fs", "git", "search", "shell", "test"} {
		if !strings.Contains(text, name) {
			t.Fatalf("missing tool %q in output:\n%s", name, text)
		}
	}
	if !strings.Contains(text, "CONFLICTS: none") {
		t.Fatalf("built-in registry should be conflict-free:\n%s", text)
	}
	// find_tool must not burn schema budget while the deferred tier is empty.
	// (Match a listing row, not the DEFERRED section header that names it.)
	if strings.Contains(text, "\n  find_tool") {
		t.Fatalf("finder registered with no deferred tools:\n%s", text)
	}
}
