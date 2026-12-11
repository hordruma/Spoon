// SPDX-License-Identifier: Apache-2.0
package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPortfolioPreferencesAndHandoffRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "portfolio.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	projectPath := filepath.Join(t.TempDir(), "alpha")
	if err := s.PutProject(ctx, Project{ID: "alpha", Name: "Alpha", Path: projectPath}); err != nil {
		t.Fatal(err)
	}
	prefs := PortfolioPreferences{ProfileID: "reference", ProtectFocus: true, MaxActiveProjects: 2, WorkspaceMode: "split", VisibleLanes: 2, CurrentProjectID: "alpha", AttentionAperture: "split", MemoryAnchor: true, TimeAnchors: true, FirstStepSupport: true, SwitchGuard: true, ReduceMotion: true, LargeText: true, PlainLanguage: true, CaptureShelf: true, QuietStatus: true, EmphasizeVerification: true}
	if err := s.PutPortfolioPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	got, err := s.PortfolioPreferences(ctx, "reference")
	if err != nil || !got.ProtectFocus || got.CurrentProjectID != "alpha" || got.WorkspaceMode != "split" || got.VisibleLanes != 2 || got.AttentionAperture != "split" || !got.MemoryAnchor || !got.TimeAnchors || !got.FirstStepSupport || !got.SwitchGuard || !got.ReduceMotion || !got.LargeText || !got.PlainLanguage || !got.CaptureShelf || !got.QuietStatus || !got.EmphasizeVerification {
		t.Fatalf("prefs=%+v err=%v", got, err)
	}
	h := HandoffPacket{ID: "h1", ProjectID: "alpha", Summary: "Tests pass", OpenDecision: "Approve release", ResumeAction: "Review release"}
	if err := s.PutHandoff(ctx, h); err != nil {
		t.Fatal(err)
	}
	handoffs, err := s.Handoffs(ctx)
	if err != nil || len(handoffs) != 1 || handoffs[0].ResumeAction != h.ResumeAction {
		t.Fatalf("handoffs=%+v err=%v", handoffs, err)
	}
}

func TestPortfolioPreferencesDefaultWithoutProfileRecord(t *testing.T) {
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "default.db"), &memoryKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	prefs, err := s.PortfolioPreferences(context.Background(), "new-user")
	if err != nil || prefs.ProfileID != "new-user" || prefs.MaxActiveProjects != 0 || prefs.WorkspaceMode != "adaptive" || prefs.AttentionAperture != "adaptive" || !prefs.MemoryAnchor || !prefs.PlainLanguage || !prefs.CaptureShelf || !prefs.EmphasizeVerification {
		t.Fatalf("prefs=%+v err=%v", prefs, err)
	}
}
