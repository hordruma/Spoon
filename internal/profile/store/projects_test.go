// SPDX-License-Identifier: Apache-2.0
package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestProjectAndSwarmRepositories(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "ui.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProject(ctx, Project{ID: "p", Name: "Spoon", Path: "C:/Spoon", Pinned: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSwarm(ctx, SwarmRun{ID: "s", ProjectID: "p", Goal: "Build UI", Agents: []SwarmAgent{{ID: "a", Name: "Designer", Role: "design", Status: "working"}}}); err != nil {
		t.Fatal(err)
	}
	ps, _ := s.Projects(ctx)
	runs, err := s.Swarms(ctx)
	if err != nil || len(ps) != 1 || len(runs) != 1 || len(runs[0].Agents) != 1 {
		t.Fatalf("projects=%+v runs=%+v err=%v", ps, runs, err)
	}
}
