// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectorHookCommand(t *testing.T) {
	old := profileKeyStore
	profileKeyStore = &cliMemoryKeys{values: map[string]string{}}
	t.Cleanup(func() { profileKeyStore = old })
	cmd := newConnectorHookCmd()
	var out bytes.Buffer
	cmd.SetIn(strings.NewReader(`{"hook_event_name":"SessionStart","cwd":"C:/repo","model":"claude-x","permission_mode":"default"}`))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--host", "claude-code", "--db", filepath.Join(t.TempDir(), "hook.db")})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["hookSpecificOutput"] == nil {
		t.Fatalf("response=%v", response)
	}
}

func TestConnectorExampleIsValidJSON(t *testing.T) {
	cmd := newConnectorExampleCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--host", "claude-code"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(out.Bytes(), &config); err != nil {
		t.Fatalf("invalid config: %v\n%s", err, out.String())
	}
	if config["hooks"] == nil {
		t.Fatalf("config=%v", config)
	}
}

func TestDefaultConnectorDBPathHonorsEnvironment(t *testing.T) {
	want := filepath.Join(t.TempDir(), "demo.db")
	t.Setenv("SPOON_DB_PATH", want)
	got, err := defaultConnectorDBPath()
	if err != nil || got != want {
		t.Fatalf("path=%q want=%q err=%v", got, want, err)
	}
}
