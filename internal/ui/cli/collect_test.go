// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func TestCollectDerivesAndStoresPassiveReadings(t *testing.T) {
	keys := &cliMemoryKeys{values: map[string]string{}}
	old := profileKeyStore
	profileKeyStore = keys
	t.Cleanup(func() { profileKeyStore = old })

	db := filepath.Join(t.TempDir(), "profile.db")
	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatal(err)
	}

	// Seed 20 command events (5 failures) directly into the store.
	ctx := context.Background()
	s, err := store.Open(ctx, db, keys)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		code := 0
		if i < 5 {
			code = 1
		}
		if _, err := s.AppendEvent(ctx, store.EventRecord{
			Type: "tool.exec", Source: "codex",
			Data: map[string]any{"projectId": "p", "exitCode": code},
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	collect := newCollectCmd()
	var out bytes.Buffer
	collect.SetOut(&out)
	collect.SetArgs([]string{"reference", "--db", db})
	if err := collect.Execute(); err != nil {
		t.Fatalf("collect: %v", err)
	}
	if !strings.Contains(out.String(), "task_monitoring") {
		t.Fatalf("expected a task_monitoring passive reading:\n%s", out.String())
	}

	// The passive reading must be the effective deployment value now (it outranks
	// nothing else here, but confirm it is stored with passive provenance).
	s2, err := store.Open(ctx, db, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	readings, err := s2.Readings(ctx, "reference", "task_monitoring")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range readings {
		if r.Provenance == scoring.Passive && r.Axis == scoring.Deployment {
			found = true
		}
	}
	if !found {
		t.Fatalf("no passive/deployment task_monitoring reading stored: %+v", readings)
	}
}
