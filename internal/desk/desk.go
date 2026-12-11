// SPDX-License-Identifier: Apache-2.0

// Package desk is the UI-neutral model of the Spoon mission desk: everything a
// renderer (terminal, web, or otherwise) needs to show and steer the portfolio
// — snapshot assembly, adaptive presentation, project selection and handoffs,
// preferences, and the capacity battery — with no assumptions about how it is
// drawn or bound.
package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/adapt"
	"github.com/hordruma/spoon/internal/orchestrator"
	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/workload"
)

// Desk wraps a profile store and the context its operations run under. It is
// safe to construct with a nil store; every store-backed operation then reports
// that the store is unavailable instead of panicking.
type Desk struct {
	ctx     context.Context
	dbPath  string
	store   *store.Store
	battery *batterySessionState
}

// Snapshot is one consistent read of the desk: the JSON tags are stable so any
// renderer can consume the same structs.
type Snapshot struct {
	Projects     []store.Project            `json:"projects"`
	Swarms       []store.SwarmRun           `json:"swarms"`
	Presentation Presentation               `json:"presentation"`
	Workload     workload.Assessment        `json:"workload"`
	Schedule     orchestrator.Schedule      `json:"schedule"`
	Preferences  store.PortfolioPreferences `json:"preferences"`
	Handoffs     []store.HandoffPacket      `json:"handoffs"`
	Connectors   []ConnectorStatus          `json:"connectors"`
	Events       []store.EventRecord        `json:"events"`
	Evidence     []EvidenceRecord           `json:"evidence"`
	GeneratedAt  time.Time                  `json:"generatedAt"`
}
type ConnectorStatus struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	State      string    `json:"state"`
	LastEvent  string    `json:"lastEvent"`
	LastSeen   time.Time `json:"lastSeen"`
	EventCount int       `json:"eventCount"`
}
type EvidenceRecord struct {
	EventID    int64     `json:"eventId"`
	ProjectID  string    `json:"projectId"`
	RunID      string    `json:"runId"`
	Engine     string    `json:"engine"`
	Title      string    `json:"title"`
	Summary    string    `json:"summary"`
	Command    string    `json:"command"`
	File       string    `json:"file"`
	Output     string    `json:"output"`
	ExitCode   string    `json:"exitCode"`
	Status     string    `json:"status"`
	OccurredAt time.Time `json:"occurredAt"`
}
type ProjectInput struct {
	ID, Name, Path string
	Pinned         bool
}
type AdaptivePreferencesInput struct {
	AttentionAperture     string `json:"attentionAperture"`
	MemoryAnchor          bool   `json:"memoryAnchor"`
	TimeAnchors           bool   `json:"timeAnchors"`
	FirstStepSupport      bool   `json:"firstStepSupport"`
	SwitchGuard           bool   `json:"switchGuard"`
	ReduceMotion          bool   `json:"reduceMotion"`
	LargeText             bool   `json:"largeText"`
	PlainLanguage         bool   `json:"plainLanguage"`
	CaptureShelf          bool   `json:"captureShelf"`
	QuietStatus           bool   `json:"quietStatus"`
	EmphasizeVerification bool   `json:"emphasizeVerification"`
}

// New wraps an already-open store. The caller keeps ownership of the store;
// Close is a no-op for a Desk built this way.
func New(ctx context.Context, s *store.Store) *Desk { return &Desk{ctx: ctx, store: s} }

// Open opens (or creates) the profile database at dbPath and makes sure the
// default profile exists so first-run features that need a profile row (the
// capacity battery, preferences) work without a CLI step. The returned Desk
// owns the store and releases it on Close.
func Open(ctx context.Context, dbPath string) (*Desk, error) {
	s, err := store.Open(ctx, dbPath, nil)
	if err != nil {
		return nil, fmt.Errorf("profile store is unavailable: %w", err)
	}
	d := &Desk{ctx: ctx, dbPath: dbPath, store: s}
	d.EnsureDefaultProfile()
	return d, nil
}

// DatabasePath reports which database file the desk is bound to (empty when
// the Desk wraps a store it did not open).
func (d *Desk) DatabasePath() string { return d.dbPath }

// Store exposes the wrapped store for callers that need operations the desk
// does not model. It is nil when the desk has no store.
func (d *Desk) Store() *store.Store { return d.store }

// Close releases the store if this Desk opened it. It is safe to call more
// than once.
func (d *Desk) Close() {
	if d.store != nil && d.dbPath != "" {
		d.store.Close()
		d.store = nil
	}
}

// EnsureDefaultProfile creates the profile the desk binds to when the database
// is fresh. An existing profile is never modified.
func (d *Desk) EnsureDefaultProfile() {
	if d.store == nil {
		return
	}
	id := DefaultProfileID()
	if _, err := d.store.Profile(d.ctx, id); err == nil || !errors.Is(err, store.ErrNotFound) {
		return
	}
	_ = d.store.PutProfile(d.ctx, store.Profile{ID: id, Name: id})
}

// requireStore is the shared guard for every operation that touches the store.
func (d *Desk) requireStore() error {
	if d.store != nil {
		return nil
	}
	return fmt.Errorf("profile store is unavailable")
}

// DefaultProfileID resolves which profile the desk binds to. SPOON_PROFILE
// overrides the default so one install can serve differently named profiles.
func DefaultProfileID() string {
	if id := strings.TrimSpace(os.Getenv("SPOON_PROFILE")); id != "" {
		return id
	}
	return "reference"
}
func (d *Desk) Snapshot(profileID, mode string) (Snapshot, error) {
	if err := d.requireStore(); err != nil {
		return Snapshot{}, err
	}
	projects, err := d.store.Projects(d.ctx)
	if err != nil {
		return Snapshot{}, err
	}
	swarms, err := d.store.Swarms(d.ctx)
	if err != nil {
		return Snapshot{}, err
	}
	markStale(swarms, time.Now())
	readings, _ := d.store.Readings(d.ctx, profileID, "")
	prefs, err := d.store.PortfolioPreferences(d.ctx, profileID)
	if err != nil {
		return Snapshot{}, err
	}
	if prefs.CurrentProjectID == "" && len(projects) > 0 {
		prefs.CurrentProjectID = projects[0].ID
	}
	// Handoffs and events are fetched before assessing load because the
	// coordination-load signals derive context switches from saved handoffs
	// and risky actions from the connector event log.
	handoffs, err := d.store.Handoffs(d.ctx)
	if err != nil {
		return Snapshot{}, err
	}
	eventRecords, err := d.store.Events(d.ctx, 300)
	if err != nil {
		return Snapshot{}, err
	}
	signals := portfolioSignals(projects, swarms, readings, handoffs, eventRecords)
	signals.ForceProtect = prefs.ProtectFocus
	signals.MaxActiveOverride = prefs.MaxActiveProjects
	load := workload.Assess(signals)
	view := AdaptivePresentationWithPreferences(readings, mode, load.Tier, PresentationPreferences{WorkspaceMode: prefs.WorkspaceMode, VisibleLanes: prefs.VisibleLanes})
	items, err := d.store.WorkItems(d.ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(items) == 0 {
		items = swarmWorkItems(swarms)
	}
	return Snapshot{
		Projects: projects, Swarms: swarms, Presentation: view, Workload: load,
		Schedule: orchestrator.Plan(items, prefs.CurrentProjectID, load), Preferences: prefs,
		Handoffs: handoffs, Connectors: connectorStatuses(eventRecords), Events: eventRecords,
		Evidence: evidenceRecords(eventRecords), GeneratedAt: time.Now().UTC(),
	}, nil
}

func connectorStatuses(records []store.EventRecord) []ConnectorStatus {
	bySource := map[string]*ConnectorStatus{}
	for _, record := range records {
		status := bySource[record.Source]
		if status == nil {
			status = &ConnectorStatus{ID: record.Source, Name: connectorName(record.Source), State: "seen", LastEvent: record.Type, LastSeen: record.OccurredAt}
			bySource[record.Source] = status
		}
		status.EventCount++
	}
	out := make([]ConnectorStatus, 0, len(bySource))
	for _, status := range bySource {
		if time.Since(status.LastSeen) <= 5*time.Minute {
			status.State = "receiving"
		} else {
			status.State = "idle"
		}
		out = append(out, *status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

func evidenceRecords(records []store.EventRecord) []EvidenceRecord {
	out := make([]EvidenceRecord, 0)
	for _, record := range records {
		// A command's start event duplicates its completion event minus the
		// verdict; evidence is the completed record.
		if record.Type == "tool.started" {
			continue
		}
		command, output := eventString(record.Data, "command"), eventString(record.Data, "output")
		file := eventString(record.Data, "file")
		exit, hasExit := record.Data["exitCode"]
		if command == "" && output == "" && file == "" && !hasExit {
			continue
		}
		status := eventString(record.Data, "status")
		exitText := ""
		if hasExit {
			exitText = fmt.Sprint(exit)
			status = "completed"
			if exitText != "0" {
				status = "failed"
			}
		}
		title := eventString(record.Data, "toolName")
		if title == "" {
			title = record.Type
		}
		if exitText != "" {
			title += " · exit " + exitText
		}
		out = append(out, EvidenceRecord{EventID: record.ID, ProjectID: eventString(record.Data, "projectId"), RunID: eventString(record.Data, "runId"), Engine: connectorName(record.Source), Title: title, Summary: eventString(record.Data, "summary"), Command: command, File: file, Output: output, ExitCode: exitText, Status: status, OccurredAt: record.OccurredAt})
	}
	return out
}

func eventString(data map[string]any, key string) string {
	if value, ok := data[key].(string); ok {
		return value
	}
	return ""
}
func connectorName(source string) string {
	switch source {
	case "codex":
		return "Codex"
	case "claude-code":
		return "Claude Code"
	case "claude-flow":
		return "Claude Flow"
	default:
		if source == "" {
			return "Unknown connector"
		}
		return source
	}
}

func (d *Desk) SetPortfolioControls(profileID string, protectFocus bool, maxActiveProjects int) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	prefs, err := d.store.PortfolioPreferences(d.ctx, profileID)
	if err != nil {
		return err
	}
	prefs.ProtectFocus, prefs.MaxActiveProjects = protectFocus, maxActiveProjects
	return d.store.PutPortfolioPreferences(d.ctx, prefs)
}

func (d *Desk) SetWorkspacePreferences(profileID, workspaceMode string, visibleLanes int) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	prefs, err := d.store.PortfolioPreferences(d.ctx, profileID)
	if err != nil {
		return err
	}
	prefs.WorkspaceMode, prefs.VisibleLanes = workspaceMode, visibleLanes
	return d.store.PutPortfolioPreferences(d.ctx, prefs)
}

func (d *Desk) SetAdaptivePreferences(profileID string, in AdaptivePreferencesInput) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	prefs, err := d.store.PortfolioPreferences(d.ctx, profileID)
	if err != nil {
		return err
	}
	prefs.AttentionAperture = in.AttentionAperture
	prefs.MemoryAnchor = in.MemoryAnchor
	prefs.TimeAnchors = in.TimeAnchors
	prefs.FirstStepSupport = in.FirstStepSupport
	prefs.SwitchGuard = in.SwitchGuard
	prefs.ReduceMotion = in.ReduceMotion
	prefs.LargeText = in.LargeText
	prefs.PlainLanguage = in.PlainLanguage
	prefs.CaptureShelf = in.CaptureShelf
	prefs.QuietStatus = in.QuietStatus
	prefs.EmphasizeVerification = in.EmphasizeVerification
	return d.store.PutPortfolioPreferences(d.ctx, prefs)
}

func (d *Desk) SelectProject(profileID, projectID string) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	projects, err := d.store.Projects(d.ctx)
	if err != nil {
		return err
	}
	found := false
	for _, project := range projects {
		if project.ID == projectID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("project %q: %w", projectID, store.ErrNotFound)
	}
	prefs, err := d.store.PortfolioPreferences(d.ctx, profileID)
	if err != nil {
		return err
	}
	// Only save a place for a project that still exists: a stale pointer (for
	// example after a project was removed) must not block the switch.
	current := prefs.CurrentProjectID
	currentExists := false
	for _, project := range projects {
		if project.ID == current {
			currentExists = true
			break
		}
	}
	if currentExists && current != projectID {
		if _, err := d.createHandoff(current); err != nil {
			return err
		}
	}
	prefs.CurrentProjectID = projectID
	return d.store.PutPortfolioPreferences(d.ctx, prefs)
}

func (d *Desk) CreateHandoff(projectID string) (store.HandoffPacket, error) {
	if err := d.requireStore(); err != nil {
		return store.HandoffPacket{}, err
	}
	return d.createHandoff(projectID)
}

// ResumeHandoff resolves the saved work item to a workspace destination and
// consumes the packet so a stale resume prompt cannot be shown again.
func (d *Desk) ResumeHandoff(handoffID string) (string, error) {
	if err := d.requireStore(); err != nil {
		return "", err
	}
	handoffs, err := d.store.Handoffs(d.ctx)
	if err != nil {
		return "", err
	}
	var selected *store.HandoffPacket
	for i := range handoffs {
		if handoffs[i].ID == handoffID && handoffs[i].Status != "consumed" {
			selected = &handoffs[i]
			break
		}
	}
	if selected == nil {
		return "", fmt.Errorf("handoff %q is not ready", handoffID)
	}
	destination := "portfolio"
	items, err := d.store.WorkItems(d.ctx)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		if item.ID != selected.FromWorkItemID {
			continue
		}
		if item.NeedsUser {
			destination = "decisions"
		} else {
			destination = "agents"
		}
		break
	}
	if destination == "portfolio" && selected.OpenDecision != "" {
		destination = "decisions"
	}
	if err := d.store.ConsumeHandoff(d.ctx, handoffID); err != nil {
		return "", err
	}
	return destination, nil
}

func (d *Desk) ApplyWorkItemAction(id, action string) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	return d.store.ApplyWorkItemAction(d.ctx, id, action)
}
func (d *Desk) AddProject(in ProjectInput) error {
	if err := d.requireStore(); err != nil {
		return err
	}
	if in.ID == "" {
		in.ID = fmt.Sprintf("project-%d", time.Now().UnixNano())
	}
	path, err := filepath.Abs(in.Path)
	if err != nil {
		return err
	}
	return d.store.PutProject(d.ctx, store.Project{ID: in.ID, Name: in.Name, Path: path, Pinned: in.Pinned})
}

// ProjectSuggestion is a repository found on disk that could become a project.
type ProjectSuggestion struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// projectDiscoveryRoots is a seam so tests can point discovery at a fixture
// tree instead of the real home directory.
var projectDiscoveryRoots = defaultProjectDiscoveryRoots

func defaultProjectDiscoveryRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{
		filepath.Join(home, "Documents", "GitHub"),
		filepath.Join(home, "GitHub"),
		filepath.Join(home, "code"),
		filepath.Join(home, "dev"),
		filepath.Join(home, "src"),
		filepath.Join(home, "Projects"),
		filepath.Join(home, "projects"),
		filepath.Join(home, "work"),
	}
}

// DiscoverProjects lists git repositories in the usual project roots (plus the
// parents of already-added projects) that are not yet in the portfolio, newest
// first. A renderer offers these as one-step additions: recognition instead
// of recalling and typing a filesystem path.
func (d *Desk) DiscoverProjects() ([]ProjectSuggestion, error) {
	if err := d.requireStore(); err != nil {
		return nil, err
	}
	projects, err := d.store.Projects(d.ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(projects))
	roots := make([]string, 0, 8)
	seenRoot := make(map[string]bool)
	addRoot := func(root string) {
		if root != "" && !seenRoot[root] {
			seenRoot[root] = true
			roots = append(roots, root)
		}
	}
	for _, project := range projects {
		known[filepath.Clean(project.Path)] = true
		addRoot(filepath.Dir(project.Path))
	}
	for _, root := range projectDiscoveryRoots() {
		addRoot(root)
	}
	out := make([]ProjectSuggestion, 0)
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			path := filepath.Join(root, entry.Name())
			if known[filepath.Clean(path)] {
				continue
			}
			if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
				continue
			}
			modified := time.Time{}
			if info, err := entry.Info(); err == nil {
				modified = info.ModTime()
			}
			out = append(out, ProjectSuggestion{Name: entry.Name(), Path: path, ModifiedAt: modified})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.After(out[j].ModifiedAt) })
	if len(out) > 24 {
		out = out[:24]
	}
	return out, nil
}

// staleAfter is how long a connector-observed run may go without an event
// before the desk stops counting it as moving. Hosts that die without sending
// a stop event would otherwise leave "working" agents on the desk forever.
const staleAfter = 30 * time.Minute

// markStale downgrades running runs (and their working agents) that have not
// reported within staleAfter to "stale", so they neither count as moving nor
// as active work, while remaining visible with their last known goal.
func markStale(swarms []store.SwarmRun, now time.Time) {
	for i := range swarms {
		run := &swarms[i]
		if run.Status != "running" || now.Sub(run.UpdatedAt) <= staleAfter {
			continue
		}
		run.Status = "stale"
		for j := range run.Agents {
			if st := run.Agents[j].Status; st == "working" || st == "running" {
				run.Agents[j].Status = "stale"
			}
		}
	}
}

func portfolioSignals(projects []store.Project, swarms []store.SwarmRun, readings []store.StoredReading, handoffs []store.HandoffPacket, events []store.EventRecord) workload.Signals {
	active := map[string]bool{}
	s := workload.Signals{}
	for _, p := range projects {
		if p.Status == "active" {
			active[p.ID] = true
		}
	}
	for _, run := range swarms {
		if run.Status != "running" {
			continue
		}
		active[run.ProjectID] = true
		for _, agent := range run.Agents {
			if agent.Status == "running" || agent.Status == "working" {
				s.RunningAgents++
			}
			if agent.Status == "blocked" {
				s.BlockedDecisions++
			}
		}
	}
	s.ActiveProjects = len(active)
	s.ContextSwitches = recentContextSwitches(handoffs)
	s.RiskyActions = recentRiskyActions(events)
	// Support need comes from adapt.FromReadings so the tier engine and the
	// adaptation engine share one polarity source of truth (need = 1 - spared,
	// presence-based). This is what makes a maximal-impairment 0.0 reading
	// register as full need in both places.
	scored := make([]scoring.Reading, 0, len(readings))
	for _, r := range readings {
		scored = append(scored, r.Reading)
	}
	sup := adapt.FromReadings(scored)
	s.AttentionSupport = sup.Attention
	s.InitiationSupport = sup.Initiation
	s.MonitoringSupport = sup.TaskMonitoring
	s.WorkingMemorySupport = sup.WorkingMemory
	return s
}

// coordinationWindow bounds how far back handoffs and connector events count
// toward live coordination load. Older records are real history but no longer
// describe the person's current attentional churn.
const coordinationWindow = 2 * time.Hour

// recentContextSwitches estimates recent project switches from saved handoffs.
// Every project switch (and every explicit stop-and-save) persists exactly one
// handoff packet, so a handoff is the store's own honest record of a context
// switch. We count only packets created inside coordinationWindow; consumed
// packets still count because the switch happened. This is a conservative
// lower bound — switches that never triggered a save are not fabricated.
func recentContextSwitches(handoffs []store.HandoffPacket) int {
	cutoff := time.Now().UTC().Add(-coordinationWindow)
	count := 0
	for _, h := range handoffs {
		if h.CreatedAt.After(cutoff) {
			count++
		}
	}
	return count
}

// recentRiskyActions counts connector events inside coordinationWindow whose
// recorded command is destructive, mirroring the engine's RiskDestructive set
// (rm -rf, force-push, history rewrite, DROP TABLE). We only classify from the
// command string the connector already persisted; when no command is present we
// do not guess, so this is a conservative lower bound rather than an alarm.
func recentRiskyActions(events []store.EventRecord) int {
	cutoff := time.Now().UTC().Add(-coordinationWindow)
	count := 0
	for _, e := range events {
		if e.OccurredAt.Before(cutoff) {
			continue
		}
		if isDestructiveCommand(eventString(e.Data, "command")) {
			count++
		}
	}
	return count
}

// isDestructiveCommand reports whether a command matches the irreversible,
// off-the-safety-cliff patterns the engine documents as RiskDestructive. It is a
// substring heuristic on the persisted command text, deliberately narrow so a
// merely-risky action (a plain `rm file`, a non-force `git push`) is not
// counted.
func isDestructiveCommand(command string) bool {
	c := strings.ToLower(command)
	if c == "" {
		return false
	}
	patterns := []string{
		"rm -rf", "rm -fr", "rm -r -f", "rm -f -r",
		"git push --force", "git push -f", "--force-with-lease",
		"git reset --hard", "git filter-branch", "filter-repo",
		"drop table", "drop database", "truncate table",
		"mkfs", "dd if=",
	}
	for _, p := range patterns {
		if strings.Contains(c, p) {
			return true
		}
	}
	return false
}

func swarmWorkItems(swarms []store.SwarmRun) []orchestrator.WorkItem {
	var out []orchestrator.WorkItem
	for _, run := range swarms {
		if run.Status != "running" {
			continue
		}
		for i, agent := range run.Agents {
			blocked := agent.Status == "blocked"
			out = append(out, orchestrator.WorkItem{ID: run.ID + ":" + agent.ID, ProjectID: run.ProjectID, Title: agent.Name + ": " + agent.Role, Status: agent.Status, Priority: len(run.Agents) - i, NeedsUser: blocked, Autonomous: !blocked})
		}
	}
	return out
}

func (d *Desk) createHandoff(projectID string) (store.HandoffPacket, error) {
	items, err := d.store.WorkItems(d.ctx)
	if err != nil {
		return store.HandoffPacket{}, err
	}
	swarms, err := d.store.Swarms(d.ctx)
	if err != nil {
		return store.HandoffPacket{}, err
	}
	h := store.HandoffPacket{ID: fmt.Sprintf("handoff-%d", time.Now().UnixNano()), ProjectID: projectID, ResumeAction: "Review project status", Status: "ready"}
	// A resume action should name real work, not boilerplate: fall back to the
	// last recorded command for this project so "welcome back" means something.
	if events, err := d.store.Events(d.ctx, 300); err == nil {
		for _, event := range events {
			if eventString(event.Data, "projectId") != projectID {
				continue
			}
			if command := eventString(event.Data, "command"); command != "" {
				status := eventString(event.Data, "status")
				if status == "" {
					status = "recorded"
				}
				if len(command) > 72 {
					command = command[:69] + "..."
				}
				h.ResumeAction = fmt.Sprintf("Last ran: %s (%s)", command, status)
				break
			}
		}
	}
	for _, item := range items {
		if item.ProjectID != projectID || item.Status == "done" {
			continue
		}
		h.FromWorkItemID, h.ResumeAction = item.ID, item.Title
		if item.NeedsUser {
			h.OpenDecision = item.Title
		}
		break
	}
	for _, run := range swarms {
		if run.ProjectID != projectID {
			continue
		}
		for i := len(run.Agents) - 1; i >= 0; i-- {
			if run.Agents[i].Summary != "" {
				h.Summary = run.Agents[i].Summary
				break
			}
		}
		if h.Summary == "" {
			h.Summary = run.Goal
		}
		break
	}
	if h.Summary == "" {
		h.Summary = "No recorded activity for this project yet."
	}
	if err := d.store.PutHandoff(d.ctx, h); err != nil {
		return store.HandoffPacket{}, err
	}
	return h, nil
}
