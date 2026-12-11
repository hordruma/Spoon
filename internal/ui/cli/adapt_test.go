// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdaptCommandReflectsProfile(t *testing.T) {
	old := profileKeyStore
	profileKeyStore = &cliMemoryKeys{values: map[string]string{}}
	t.Cleanup(func() { profileKeyStore = old })

	dir := t.TempDir()
	db := filepath.Join(dir, "profile.db")

	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatalf("create: %v", err)
	}

	// BRIEF-A with severe task-monitoring and working-memory impairment.
	report := filepath.Join(dir, "brief.json")
	raw, _ := json.Marshal(map[string]any{
		"instrument": "BRIEF-A",
		"scores":     map[string]float64{"task_monitor_t": 85, "working_memory_t": 82, "initiate_t": 80},
	})
	if err := os.WriteFile(report, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	imp := newProfileImportCmd(&db)
	imp.SetArgs([]string{report, "--profile", "reference", "--assessment", "brief-1"})
	if err := imp.Execute(); err != nil {
		t.Fatalf("import: %v", err)
	}

	adaptCmd := newAdaptCmd()
	var out bytes.Buffer
	adaptCmd.SetOut(&out)
	adaptCmd.SetArgs([]string{"reference", "--db", db})
	if err := adaptCmd.Execute(); err != nil {
		t.Fatalf("adapt: %v", err)
	}
	for _, want := range []string{"verification", "re-anchor", "initiation"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("adapt output missing %q:\n%s", want, out.String())
		}
	}
}
