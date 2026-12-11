// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/profile/store"
)

type cliMemoryKeys struct{ values map[string]string }

func (m *cliMemoryKeys) Get(service, account string) (string, error) {
	v, ok := m.values[service+":"+account]
	if !ok {
		return "", store.ErrKeyNotFound
	}
	return v, nil
}
func (m *cliMemoryKeys) Set(service, account, secret string) error {
	m.values[service+":"+account] = secret
	return nil
}

func TestProfileCLIEndToEnd(t *testing.T) {
	old := profileKeyStore
	profileKeyStore = &cliMemoryKeys{values: map[string]string{}}
	t.Cleanup(func() { profileKeyStore = old })
	dir := t.TempDir()
	db := filepath.Join(dir, "profile.db")
	report := filepath.Join(dir, "brief.json")
	raw, _ := json.Marshal(map[string]any{"instrument": "BRIEF-A", "scores": map[string]float64{"working_memory_t": 80, "task_monitor_t": 75}})
	if err := os.WriteFile(report, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	runCLI := func(args ...string) string {
		t.Helper()
		cmd := NewRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v (%s)", args, err, out.String())
		}
		return out.String()
	}
	runCLI("profile", "--db", db, "create", "reference", "--name", "Reference")
	if got := runCLI("profile", "--db", db, "import", report, "--profile", "reference", "--assessment", "brief-1"); !strings.Contains(got, "imported 2 readings") {
		t.Fatalf("import=%q", got)
	}
	got := runCLI("profile", "--db", db, "show", "reference")
	if !strings.Contains(got, "working_memory") || !strings.Contains(got, "task_monitoring") {
		t.Fatalf("show=%q", got)
	}
	file, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "Reference") || strings.HasPrefix(string(file), "SQLite format 3") {
		t.Fatal("CLI database is not encrypted")
	}
}
