// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/profile/store"
)

func TestRunWithRouterSelectsRecordsAndPersists(t *testing.T) {
	keys := &cliMemoryKeys{values: map[string]string{}}
	oldKeys := profileKeyStore
	profileKeyStore = keys
	t.Cleanup(func() { profileKeyStore = oldKeys })

	oldProv := runProviderFor
	runProviderFor = func(string) (engine.Provider, error) { return fakeSwarmProvider{}, nil }
	t.Cleanup(func() { runProviderFor = oldProv })

	db := filepath.Join(t.TempDir(), "profile.db")

	cmd := newRunCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{
		"do the thing", "--model", "ignored", "--yes", "--db", db,
		"--candidate", "sonnet=anthropic:claude-sonnet-5@3/15",
		"--candidate", "local=ollama:llama3",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out.String(), "handled:") {
		t.Fatalf("expected the agent's answer on stdout, got %q", out.String())
	}

	// The bandit state must have been persisted under the default scope.
	s, err := store.Open(context.Background(), db, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := s.RouterState(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if state == "" || !strings.Contains(state, "arms") {
		t.Fatalf("router state not persisted: %q", state)
	}
}
