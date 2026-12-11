// SPDX-License-Identifier: Apache-2.0

package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/orchestrator"
	"github.com/hordruma/spoon/internal/profile/store"
)

// IngestResult identifies the durable records created from one real host hook.
type IngestResult struct {
	EventID, ProjectID, RunID, WorkItemID string
}

// PersistHook normalizes one host lifecycle notification and projects it into
// Spoon's append-only event log plus the current project/swarm/work-item views.
// It stores only selected evidence fields, never the complete hook payload.
func PersistHook(ctx context.Context, s *store.Store, hook HookEvent) (IngestResult, error) {
	if s == nil {
		return IngestResult{}, fmt.Errorf("profile store is unavailable")
	}
	now := eventTime(hook.Raw)
	projectID, projectPath, projectName, err := ensureHookProject(ctx, s, hook.CWD)
	if err != nil {
		return IngestResult{}, err
	}
	typeName, phase, status := normalizeLifecycle(hook.Event)
	runID := stableRunID(hook.Host, hook.SessionID, projectID)
	taskID := firstNonEmpty(hook.TurnID, nestedString(hook.Raw, "tool_use_id"), nestedString(hook.Raw, "task_id"))
	if taskID == "" && runID != "" {
		taskID = runID
	}
	data := map[string]any{
		"hostEvent": hook.Event,
		"phase":     phase,
		"status":    status,
	}
	putIf(data, "projectId", projectID)
	putIf(data, "projectPath", projectPath)
	putIf(data, "projectName", projectName)
	putIf(data, "runId", runID)
	putIf(data, "sessionId", hook.SessionID)
	putIf(data, "turnId", hook.TurnID)
	putIf(data, "toolName", hook.ToolName)
	putIf(data, "command", hookCommand(hook.Raw))
	putIf(data, "file", hookFile(hook.Raw))
	putIf(data, "summary", hookSummary(hook.Raw))
	putIf(data, "output", boundedOutput(hook.Raw))
	if exit, ok := hookExitCode(hook.Raw); ok {
		data["exitCode"] = exit
		if exit != 0 {
			status = "failed"
			data["status"] = status
			if strings.HasPrefix(typeName, "tool.") {
				typeName = "tool.failed"
			}
		}
	}
	eventID, err := s.AppendEvent(ctx, store.EventRecord{ProfileID: hookProfileID(), TaskID: taskID, Type: typeName, Source: hook.Host, OccurredAt: now, Data: data})
	if err != nil {
		return IngestResult{}, err
	}
	if projectID == "" {
		return IngestResult{EventID: fmt.Sprint(eventID)}, nil
	}
	// The run's goal is the workspace headline: what the person asked the
	// engine to do. It is set from the prompt event's first line, bounded to a
	// row-sized headline, and then kept across the tool events that follow (a
	// per-event value would churn on every hook and put "Bash" in the hero
	// position). Until a prompt has been seen it is the host's name. The full
	// prompt text never enters the event log.
	if runID != "" {
		goal := displayHost(hook.Host) + " session"
		if existing, ok, err := s.Swarm(ctx, runID); err != nil {
			return IngestResult{}, fmt.Errorf("project connector swarm: %w", err)
		} else if ok && existing.Goal != "" {
			goal = existing.Goal
		}
		summary := hookSummary(hook.Raw)
		if headline := promptHeadline(hook.Raw); headline != "" && typeName == "task.started" {
			goal = headline
			summary = headline
		}
		agentStatus := status
		if agentStatus == "started" {
			agentStatus = "working"
		}
		agent := store.SwarmAgent{ID: runID + ":host", Name: displayHost(hook.Host), Role: "Connected coding engine", Status: agentStatus, Summary: summary, UpdatedAt: now}
		if err := s.PutSwarm(ctx, store.SwarmRun{ID: runID, ProjectID: projectID, Goal: goal, Status: runStatus(status), Provider: displayHost(hook.Host), StartedAt: now, UpdatedAt: now, Agents: []store.SwarmAgent{agent}}); err != nil {
			return IngestResult{}, fmt.Errorf("project connector swarm: %w", err)
		}
	}
	workID := ""
	if taskID != "" && (hook.ToolName != "" || strings.Contains(typeName, "task") || strings.Contains(typeName, "tool")) {
		workID = projectID + ":" + taskID
		needsUser := strings.Contains(strings.ToLower(hook.Event), "permission") || status == "blocked"
		// The command is what a coder recognizes; the tool name is the fallback.
		title := firstNonEmpty(boundedTitle(hookCommand(hook.Raw)), hook.ToolName, hookSummary(hook.Raw), hook.Event)
		if err := s.PutWorkItem(ctx, orchestrator.WorkItem{ID: workID, ProjectID: projectID, Title: title, Status: workStatus(status), NeedsUser: needsUser, Autonomous: !needsUser, Priority: 1}); err != nil {
			return IngestResult{}, fmt.Errorf("project connector work item: %w", err)
		}
	}
	return IngestResult{EventID: fmt.Sprint(eventID), ProjectID: projectID, RunID: runID, WorkItemID: workID}, nil
}

func ensureHookProject(ctx context.Context, s *store.Store, cwd string) (id, path, name string, err error) {
	if strings.TrimSpace(cwd) == "" {
		return "", "", "", nil
	}
	path, err = filepath.Abs(cwd)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve hook workspace: %w", err)
	}
	// A hook can fire from any subdirectory of a repository; the project is the
	// repository, not the directory the command happened to run in. Without
	// this, working in repo/docs/x mints a phantom "x" project.
	path = repositoryRoot(path)
	projects, err := s.Projects(ctx)
	if err != nil {
		return "", "", "", err
	}
	for _, project := range projects {
		if strings.EqualFold(filepath.Clean(project.Path), filepath.Clean(path)) {
			project.Status = "active"
			project.UpdatedAt = time.Now().UTC()
			return project.ID, path, project.Name, s.PutProject(ctx, project)
		}
	}
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(path))))
	id = "project-" + hex.EncodeToString(sum[:8])
	name = filepath.Base(path)
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = path
	}
	err = s.PutProject(ctx, store.Project{ID: id, Name: name, Path: path, Status: "active"})
	return
}

// hookProfileID resolves the profile connector events are stamped with, using
// the same override the desktop honors so one install serves any profile name.
func hookProfileID() string {
	if id := strings.TrimSpace(os.Getenv("SPOON_PROFILE")); id != "" {
		return id
	}
	return "reference"
}

// repositoryRoot walks upward from dir to the nearest ancestor containing a
// .git entry. When no repository marker exists anywhere above, dir itself is
// the honest answer.
func repositoryRoot(dir string) string {
	current := dir
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return dir
		}
		current = parent
	}
}

func normalizeLifecycle(name string) (eventType, phase, status string) {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "sessionstart") || strings.Contains(n, "session_start"):
		return "session.started", "status", "started"
	case strings.Contains(n, "subagentstart") || strings.Contains(n, "agent_spawn"):
		return "agent.started", "status", "started"
	case strings.Contains(n, "subagentstop") || strings.Contains(n, "agent_stop"):
		return "agent.completed", "complete", "completed"
	case strings.Contains(n, "sessionend") || strings.Contains(n, "session_end"):
		return "session.completed", "complete", "completed"
	case strings.Contains(n, "precompact") || strings.Contains(n, "pre_compact"):
		return "session.compacting", "status", "working"
	case strings.Contains(n, "postcompact") || strings.Contains(n, "post_compact"):
		return "session.compacted", "complete", "working"
	case strings.Contains(n, "pretool") || strings.Contains(n, "tool_start"):
		return "tool.started", "progress", "working"
	case strings.Contains(n, "posttool") || strings.Contains(n, "tool_complete"):
		return "tool.completed", "complete", "completed"
	case strings.Contains(n, "permission"):
		return "decision.required", "status", "blocked"
	case strings.Contains(n, "stop") || strings.Contains(n, "complete"):
		return "session.completed", "complete", "completed"
	case strings.Contains(n, "prompt") || strings.Contains(n, "task"):
		return "task.started", "status", "working"
	default:
		return "host.event", "status", "working"
	}
}

func stableRunID(host, sessionID, projectID string) string {
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(host + "\x00" + sessionID + "\x00" + projectID))
	return "run-" + hex.EncodeToString(sum[:8])
}

func displayHost(host string) string {
	switch host {
	case "codex":
		return "Codex"
	case "claude-code":
		return "Claude Code"
	case "claude-flow":
		return "Claude Flow"
	default:
		return host
	}
}

func runStatus(status string) string {
	if status == "completed" || status == "failed" {
		return status
	}
	return "running"
}
func workStatus(status string) string {
	switch status {
	case "completed":
		return "done"
	case "failed":
		return "failed"
	case "blocked":
		return "blocked"
	default:
		return "running"
	}
}

// boundedTitle trims a command to a list-row-sized label.
func boundedTitle(command string) string {
	command = strings.TrimSpace(command)
	if len(command) <= 72 {
		return command
	}
	return command[:69] + "..."
}

func eventTime(raw map[string]any) time.Time {
	for _, key := range []string{"timestamp", "occurred_at", "time"} {
		if value, ok := raw[key].(string); ok {
			if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
				return parsed.UTC()
			}
		}
	}
	return time.Now().UTC()
}
func hookCommand(raw map[string]any) string {
	return firstNonEmpty(nestedString(raw, "tool_input", "command"), nestedString(raw, "input", "command"), nestedString(raw, "command"))
}

// promptHeadline reduces a prompt event's text to a one-line, row-sized
// headline for the run goal. Only the first line survives, bounded like a
// command title, so the stored value is a label rather than a copy of the
// prompt.
func promptHeadline(raw map[string]any) string {
	text := nestedString(raw, "prompt")
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	return boundedTitle(text)
}

func hookSummary(raw map[string]any) string {
	return firstNonEmpty(nestedString(raw, "summary"), nestedString(raw, "tool_input", "description"))
}

// hookFile captures which file a file-shaped tool touched — for Edit/Write
// events the path is the whole story.
func hookFile(raw map[string]any) string {
	return firstNonEmpty(
		nestedString(raw, "tool_input", "file_path"),
		nestedString(raw, "tool_input", "path"),
		nestedString(raw, "tool_input", "notebook_path"),
	)
}
func boundedOutput(raw map[string]any) string {
	stdout := firstNonEmpty(
		nestedString(raw, "tool_response", "output"),
		nestedString(raw, "tool_response", "stdout"),
		nestedString(raw, "tool_response", "content"),
		nestedString(raw, "tool_output"),
		nestedString(raw, "output"),
		nestedString(raw, "result", "output"),
		nestedString(raw, "result", "stdout"),
		nestedString(raw, "result"),
	)
	stderr := firstNonEmpty(nestedString(raw, "tool_response", "stderr"), nestedString(raw, "result", "stderr"))
	text := stdout
	if stderr != "" {
		if text != "" {
			text += "\n"
		}
		text += stderr
	}
	if text == "" {
		return ""
	}
	const max = 64 << 10
	if len(text) > max {
		return text[:max] + "\n[truncated by Spoon]"
	}
	return text
}
func hookExitCode(raw map[string]any) (int, bool) {
	for _, path := range [][]string{{"exit_code"}, {"exitCode"}, {"tool_response", "exit_code"}, {"result", "exitCode"}} {
		value := nestedValue(raw, path...)
		switch code := value.(type) {
		case float64:
			return int(code), true
		case json.Number:
			parsed, err := code.Int64()
			return int(parsed), err == nil
		case int:
			return code, true
		}
	}
	return 0, false
}
func nestedString(raw map[string]any, path ...string) string {
	value := nestedValue(raw, path...)
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}
func nestedValue(raw map[string]any, path ...string) any {
	var current any = raw
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
func putIf(target map[string]any, key, value string) {
	if value != "" {
		target[key] = value
	}
}
