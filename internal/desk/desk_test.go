// SPDX-License-Identifier: Apache-2.0
package desk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/orchestrator"
	"github.com/hordruma/spoon/internal/profile/store"
)

type testKeys struct{ values map[string]string }

func (k *testKeys) Get(service, account string) (string, error) {
	value, ok := k.values[service+account]
	if !ok {
		return "", store.ErrKeyNotFound
	}
	return value, nil
}

func TestSnapshotProjectsOnlyPersistedConnectorEvidence(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "events.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProject(ctx, store.Project{ID: "real", Name: "Real", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	_, err = s.AppendEvent(ctx, store.EventRecord{ProfileID: "reference", TaskID: "turn-1", Type: "tool.completed", Source: "codex", OccurredAt: time.Now().UTC(), Data: map[string]any{"projectId": "real", "runId": "run-1", "toolName": "Bash", "command": "go test ./...", "output": "ok", "exitCode": 0}})
	if err != nil {
		t.Fatal(err)
	}
	d := New(ctx, s)
	snapshot, err := d.Snapshot("reference", "adaptive")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Connectors) != 1 || snapshot.Connectors[0].ID != "codex" || snapshot.Connectors[0].State != "receiving" {
		t.Fatalf("connectors=%+v", snapshot.Connectors)
	}
	if len(snapshot.Evidence) != 1 || snapshot.Evidence[0].Command != "go test ./..." || snapshot.Evidence[0].ExitCode != "0" {
		t.Fatalf("evidence=%+v", snapshot.Evidence)
	}
}

func TestAdaptivePreferencesPersistIndependentlyFromWorkspaceShape(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "adaptive.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutPortfolioPreferences(ctx, store.PortfolioPreferences{ProfileID: "reference", WorkspaceMode: "split", VisibleLanes: 2}); err != nil {
		t.Fatal(err)
	}
	d := New(ctx, s)
	in := AdaptivePreferencesInput{AttentionAperture: "focus", MemoryAnchor: true, TimeAnchors: true, FirstStepSupport: true, SwitchGuard: true, ReduceMotion: true, LargeText: true, PlainLanguage: true, CaptureShelf: true, QuietStatus: true, EmphasizeVerification: true}
	if err := d.SetAdaptivePreferences("reference", in); err != nil {
		t.Fatal(err)
	}
	prefs, err := s.PortfolioPreferences(ctx, "reference")
	if err != nil || prefs.WorkspaceMode != "split" || prefs.VisibleLanes != 2 || prefs.AttentionAperture != "focus" || !prefs.SwitchGuard || !prefs.LargeText || !prefs.QuietStatus || !prefs.EmphasizeVerification {
		t.Fatalf("prefs=%+v err=%v", prefs, err)
	}
}
func (k *testKeys) Set(service, account, secret string) error {
	k.values[service+account] = secret
	return nil
}

func TestPortfolioSignalsDeriveContextSwitchesAndRiskyActions(t *testing.T) {
	now := time.Now().UTC()
	handoffs := []store.HandoffPacket{
		{ID: "h1", ProjectID: "a", ResumeAction: "x", CreatedAt: now.Add(-5 * time.Minute)},
		{ID: "h2", ProjectID: "b", ResumeAction: "y", CreatedAt: now.Add(-30 * time.Minute)},
		{ID: "h3", ProjectID: "c", ResumeAction: "z", CreatedAt: now.Add(-5 * time.Hour)}, // stale, excluded by window
	}
	events := []store.EventRecord{
		{Type: "tool.completed", Source: "codex", OccurredAt: now.Add(-2 * time.Minute), Data: map[string]any{"command": "git push --force origin main"}},
		{Type: "tool.completed", Source: "codex", OccurredAt: now.Add(-3 * time.Minute), Data: map[string]any{"command": "rm -rf build/"}},
		{Type: "tool.completed", Source: "codex", OccurredAt: now.Add(-4 * time.Minute), Data: map[string]any{"command": "go test ./..."}}, // safe, not counted
		{Type: "tool.completed", Source: "codex", OccurredAt: now.Add(-1 * time.Minute), Data: map[string]any{"command": "rm report.txt"}}, // reversible rm, not destructive
		{Type: "tool.completed", Source: "codex", OccurredAt: now.Add(-5 * time.Hour), Data: map[string]any{"command": "rm -rf /old"}},     // destructive but stale
	}
	s := portfolioSignals(nil, nil, nil, handoffs, events)
	if s.ContextSwitches != 2 {
		t.Fatalf("ContextSwitches=%d, want 2", s.ContextSwitches)
	}
	if s.RiskyActions != 2 {
		t.Fatalf("RiskyActions=%d, want 2", s.RiskyActions)
	}
}

func TestSelectProjectPersistsHandoffAndFocus(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "gui.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProject(ctx, store.Project{ID: "alpha", Name: "Alpha", Path: filepath.Join(t.TempDir(), "alpha")}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutProject(ctx, store.Project{ID: "beta", Name: "Beta", Path: filepath.Join(t.TempDir(), "beta")}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPortfolioPreferences(ctx, store.PortfolioPreferences{ProfileID: "reference", CurrentProjectID: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkItem(ctx, orchestrator.WorkItem{ID: "review", ProjectID: "alpha", Title: "Review release", NeedsUser: true}); err != nil {
		t.Fatal(err)
	}
	d := New(ctx, s)
	if err := d.SelectProject("reference", "beta"); err != nil {
		t.Fatal(err)
	}
	prefs, err := s.PortfolioPreferences(ctx, "reference")
	if err != nil || prefs.CurrentProjectID != "beta" {
		t.Fatalf("prefs=%+v err=%v", prefs, err)
	}
	handoffs, err := s.Handoffs(ctx)
	if err != nil || len(handoffs) != 1 || handoffs[0].ProjectID != "alpha" || handoffs[0].ResumeAction != "Review release" {
		t.Fatalf("handoffs=%+v err=%v", handoffs, err)
	}
	destination, err := d.ResumeHandoff(handoffs[0].ID)
	if err != nil || destination != "decisions" {
		t.Fatalf("destination=%q err=%v", destination, err)
	}
	handoffs, err = s.Handoffs(ctx)
	if err != nil || handoffs[0].Status != "consumed" {
		t.Fatalf("handoffs=%+v err=%v", handoffs, err)
	}
}

func TestDefaultProfileID(t *testing.T) {
	t.Setenv("SPOON_PROFILE", "")
	if got := DefaultProfileID(); got != "reference" {
		t.Fatalf("default = %q, want reference", got)
	}
	t.Setenv("SPOON_PROFILE", "  hor  ")
	if got := DefaultProfileID(); got != "hor" {
		t.Fatalf("override = %q, want hor", got)
	}
}

func TestDiscoverProjectsFindsReposAndSkipsKnown(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "discover.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := t.TempDir()
	mk := func(name string, git bool) string {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if git {
			if err := os.MkdirAll(filepath.Join(path, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	known := mk("already-added", true)
	mk("fresh-repo", true)
	mk("plain-folder", false)
	mk(".hidden-repo", true)
	if err := s.PutProject(ctx, store.Project{ID: "p1", Name: "Known", Path: known}); err != nil {
		t.Fatal(err)
	}
	oldRoots := projectDiscoveryRoots
	projectDiscoveryRoots = func() []string { return []string{root} }
	defer func() { projectDiscoveryRoots = oldRoots }()
	d := New(ctx, s)
	found, err := d.DiscoverProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Name != "fresh-repo" {
		t.Fatalf("found = %+v, want only fresh-repo", found)
	}
}

// A run that stopped reporting long ago is shown as stale, not moving; a
// fresh one and a completed one are left alone.
func TestMarkStale(t *testing.T) {
	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	swarms := []store.SwarmRun{
		{ID: "old", Status: "running", UpdatedAt: now.Add(-48 * time.Hour), Agents: []store.SwarmAgent{{ID: "a", Status: "working"}}},
		{ID: "fresh", Status: "running", UpdatedAt: now.Add(-time.Minute), Agents: []store.SwarmAgent{{ID: "b", Status: "working"}}},
		{ID: "done", Status: "completed", UpdatedAt: now.Add(-48 * time.Hour), Agents: []store.SwarmAgent{{ID: "c", Status: "completed"}}},
	}
	markStale(swarms, now)
	if swarms[0].Status != "stale" || swarms[0].Agents[0].Status != "stale" {
		t.Fatalf("old run not marked stale: %+v", swarms[0])
	}
	if swarms[1].Status != "running" || swarms[1].Agents[0].Status != "working" {
		t.Fatalf("fresh run altered: %+v", swarms[1])
	}
	if swarms[2].Status != "completed" || swarms[2].Agents[0].Status != "completed" {
		t.Fatalf("completed run altered: %+v", swarms[2])
	}
	if portfolioSignals(nil, swarms, nil, nil, nil).RunningAgents != 1 {
		t.Fatalf("want exactly the fresh agent counted as running")
	}
}
