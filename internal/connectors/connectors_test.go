// SPDX-License-Identifier: Apache-2.0
package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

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
func (k *testKeys) Set(service, account, secret string) error {
	k.values[service+account] = secret
	return nil
}

func TestDetectHostPerPayloadShape(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			// Previously misattributed to "codex" because it carries both
			// permission_mode and model. permission_mode is a Claude Code field.
			name:    "claude-code permission_mode plus model is not codex",
			payload: `{"hook_event_name":"SessionStart","session_id":"s","cwd":"/repo","model":"claude-x","permission_mode":"default"}`,
			want:    "claude-code",
		},
		{
			name:    "claude-code identified by transcript_path",
			payload: `{"hook_event_name":"Stop","session_id":"s","cwd":"/repo","transcript_path":"/tmp/t.jsonl"}`,
			want:    "claude-code",
		},
		{
			name:    "codex notify agent-turn-complete",
			payload: `{"type":"agent-turn-complete","turn-id":"t1","last-assistant-message":"done"}`,
			want:    "codex",
		},
		{
			name:    "codex notify by hyphenated keys",
			payload: `{"input-messages":["hi"],"turn-id":"t2"}`,
			want:    "codex",
		},
		{
			name:    "claude-flow by explicit source marker",
			payload: `{"hook_event_name":"PostToolUse","permission_mode":"default","source":"claude-flow"}`,
			want:    "claude-flow",
		},
		{
			name:    "unknown shape degrades to generic",
			payload: `{"event":"something","detail":"x"}`,
			want:    "generic",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event, err := DecodeHook(strings.NewReader(tc.payload), "auto")
			if err != nil {
				t.Fatal(err)
			}
			if event.Host != tc.want {
				t.Fatalf("detected host %q want %q (event=%+v)", event.Host, tc.want, event)
			}
		})
	}
}

func TestCodexHookOutputIsNeutralNotClaudeShaped(t *testing.T) {
	event, err := DecodeHook(strings.NewReader(`{"type":"agent-turn-complete","turn-id":"t1"}`), "auto")
	if err != nil {
		t.Fatal(err)
	}
	if event.Host != "codex" {
		t.Fatalf("host=%q", event.Host)
	}
	out := HookOutput(event, SupportContext(event))
	if _, ok := out["hookSpecificOutput"]; ok {
		t.Fatalf("codex output must not be Claude-Code-shaped: %+v", out)
	}
	if out["continue"] != true {
		t.Fatalf("codex output should acknowledge: %+v", out)
	}
}
func TestHookIsSilentExceptAtSessionStart(t *testing.T) {
	for _, eventName := range []string{"PreToolUse", "PostToolUse", "UserPromptSubmit", "Stop", "SessionEnd"} {
		event := HookEvent{Host: "claude-code", Event: eventName, CWD: "/w"}
		if ctx := SupportContext(event); ctx != "" {
			t.Fatalf("%s: expected no context, got %q", eventName, ctx)
		}
		out := HookOutput(event, SupportContext(event))
		if _, ok := out["systemMessage"]; ok {
			t.Fatalf("%s: recorder must not narrate: %+v", eventName, out)
		}
		if _, ok := out["hookSpecificOutput"]; ok {
			t.Fatalf("%s: no context injection outside SessionStart: %+v", eventName, out)
		}
		if out["continue"] != true {
			t.Fatalf("%s: must acknowledge: %+v", eventName, out)
		}
	}
	start := HookEvent{Host: "claude-code", Event: "SessionStart", CWD: "/w"}
	out := HookOutput(start, SupportContext(start))
	if _, ok := out["hookSpecificOutput"]; !ok {
		t.Fatalf("SessionStart must prime the host: %+v", out)
	}
}

func TestClaudeCodeHookAdapter(t *testing.T) {
	event, err := DecodeHook(strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","permission_mode":"default"}`), "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	out := HookOutput(event, "keep the next action visible")
	if out["systemMessage"] == "" {
		t.Fatalf("output=%+v", out)
	}
}
func TestMCPAssessLoad(t *testing.T) {
	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"assess_load\",\"arguments\":{\"activeProjects\":4,\"blockedDecisions\":3}}}\n"
	var out bytes.Buffer
	if err := ServeMCP(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output=%s", out.String())
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &response); err != nil {
		t.Fatal(err)
	}
	if response["result"] == nil {
		t.Fatalf("response=%v", response)
	}
}

func TestExampleConfigsHaveNoInventedEvents(t *testing.T) {
	invented := []string{"PermissionRequest", "PostCompact", "SubagentStart"}
	real := map[string]bool{}
	for _, e := range ClaudeCodeHookEvents {
		real[e] = true
	}
	// Claude Code and Claude Flow both emit a hooks object; every key must be a
	// real Claude Code event and none of the invented names may appear.
	for _, host := range []string{"claude-code", "claude-flow"} {
		cfg, err := ExampleConfig(host, "/usr/bin/spoon")
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		raw, _ := json.Marshal(cfg)
		for _, bad := range invented {
			if strings.Contains(string(raw), bad) {
				t.Fatalf("%s config emits invented event %q: %s", host, bad, raw)
			}
		}
		hooks, ok := cfg.(map[string]any)["hooks"].(map[string]any)
		if !ok {
			t.Fatalf("%s config missing hooks object: %s", host, raw)
		}
		for name := range hooks {
			if !real[name] {
				t.Fatalf("%s config references non-Claude-Code event %q", host, name)
			}
		}
	}
	// Codex must not emit a hooks.json at all; it integrates over MCP.
	codex, err := ExampleConfig("codex", "/usr/bin/spoon")
	if err != nil {
		t.Fatal(err)
	}
	if _, hasHooks := codex.(map[string]any)["hooks"]; hasHooks {
		t.Fatalf("codex must not emit a hooks config: %+v", codex)
	}
	if _, hasMCP := codex.(map[string]any)["mcpServer"]; !hasMCP {
		t.Fatalf("codex config should describe the MCP server: %+v", codex)
	}
	if _, err := ExampleConfig("nonsense", "/usr/bin/spoon"); err == nil {
		t.Fatal("unknown host should error")
	}
}

func TestMCPPingReturnsEmptyResult(t *testing.T) {
	// A parse error must carry "id": null, and a ping must return {}.
	input := "not json\n{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"ping\"}\n"
	var out bytes.Buffer
	if err := ServeMCP(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("output=%s", out.String())
	}
	var parseErr map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &parseErr); err != nil {
		t.Fatal(err)
	}
	if v, ok := parseErr["id"]; !ok || v != nil {
		t.Fatalf("parse-error response must have id:null, got %v (present=%v)", v, ok)
	}
	var pong map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &pong); err != nil {
		t.Fatal(err)
	}
	result, ok := pong["result"].(map[string]any)
	if !ok || len(result) != 0 {
		t.Fatalf("ping result should be {}, got %v", pong["result"])
	}
}

func TestPersistHookProjectsRealHostState(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "hooks.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hook, err := DecodeHook(strings.NewReader(`{"hook_event_name":"PostToolUse","session_id":"session-1","turn_id":"turn-1","cwd":"C:/work/real-project","tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"output":"ok","exit_code":0}}`), "codex")
	if err != nil {
		t.Fatal(err)
	}
	result, err := PersistHook(ctx, s, hook)
	if err != nil {
		t.Fatal(err)
	}
	projects, _ := s.Projects(ctx)
	swarms, _ := s.Swarms(ctx)
	items, _ := s.WorkItems(ctx)
	events, _ := s.Events(ctx, 10)
	if result.ProjectID == "" || len(projects) != 1 || len(swarms) != 1 || len(items) != 1 || len(events) != 1 {
		t.Fatalf("result=%+v projects=%+v swarms=%+v items=%+v events=%+v", result, projects, swarms, items, events)
	}
	if events[0].Data["command"] != "go test ./..." || events[0].Data["exitCode"] != float64(0) {
		t.Fatalf("event=%+v", events[0])
	}
	if events[0].Data["output"] != "ok" {
		t.Fatalf("stored output=%q", events[0].Data["output"])
	}
}

func TestMCPRecordEventPersistsEvidence(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "mcp-events.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"record_event\",\"arguments\":{\"host\":\"claude-flow\",\"event\":\"tool_complete\",\"sessionId\":\"s1\",\"turnId\":\"t1\",\"cwd\":\"C:/work/atlas\",\"toolName\":\"index\",\"data\":{\"command\":\"index notes\",\"output\":\"68 notes\",\"exit_code\":0}}}}\n"
	var out bytes.Buffer
	if err := ServeMCPWithStore(strings.NewReader(input), &out, s); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &response); err != nil || response["error"] != nil {
		t.Fatalf("response=%s err=%v", out.String(), err)
	}
	events, err := s.Events(ctx, 10)
	if err != nil || len(events) != 1 || events[0].Source != "claude-flow" {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestLifecycleDistinguishesAgentStopAndCompaction(t *testing.T) {
	tests := map[string]string{
		"SubagentStop": "agent.completed",
		"PreCompact":   "session.compacting",
		"PostCompact":  "session.compacted",
		"Stop":         "session.completed",
	}
	for event, want := range tests {
		got, _, _ := normalizeLifecycle(event)
		if got != want {
			t.Errorf("normalizeLifecycle(%q)=%q want %q", event, got, want)
		}
	}
}

func TestPersistHookDoesNotCopyUserPrompt(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "private.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hook, err := DecodeHook(strings.NewReader(`{"hook_event_name":"UserPromptSubmit","session_id":"s1","turn_id":"t1","cwd":"C:/work/private","prompt":"do not persist this prompt"}`), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PersistHook(ctx, s, hook); err != nil {
		t.Fatal(err)
	}
	events, err := s.Events(ctx, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%+v err=%v", events, err)
	}
	raw, _ := json.Marshal(events[0].Data)
	if strings.Contains(string(raw), "do not persist") {
		t.Fatalf("prompt leaked into stored data: %s", raw)
	}
}

func TestPersistHookProjectsNonZeroExitAsFailure(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "failure.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hook, err := DecodeHook(strings.NewReader(`{"hook_event_name":"PostToolUse","session_id":"s1","turn_id":"t1","cwd":"C:/work/failing","tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"output":"FAIL","exit_code":1}}`), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PersistHook(ctx, s, hook); err != nil {
		t.Fatal(err)
	}
	events, _ := s.Events(ctx, 1)
	swarms, _ := s.Swarms(ctx)
	items, _ := s.WorkItems(ctx)
	if len(events) != 1 || events[0].Type != "tool.failed" || events[0].Data["status"] != "failed" {
		t.Fatalf("events=%+v", events)
	}
	if len(swarms) != 1 || swarms[0].Status != "failed" || len(items) != 1 || items[0].Status != "failed" {
		t.Fatalf("swarms=%+v items=%+v", swarms, items)
	}
}

// SessionEnd closes the run: without this the run flips back to "working"
// after Stop and stays "moving" on the desk forever.
func TestLifecycleSessionEndCompletes(t *testing.T) {
	typeName, _, status := normalizeLifecycle("SessionEnd")
	if typeName != "session.completed" || status != "completed" {
		t.Fatalf("SessionEnd -> %s/%s, want session.completed/completed", typeName, status)
	}
}

// The prompt's first line becomes the run goal (bounded), survives the tool
// events that follow, and still never enters the event log.
func TestPersistHookPromptHeadlineBecomesGoal(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "goal.db"), &testKeys{values: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	long := strings.Repeat("fix the parser ", 10)
	payloads := []string{
		`{"hook_event_name":"SessionStart","session_id":"s1","cwd":"` + dir + `"}`,
		`{"hook_event_name":"UserPromptSubmit","session_id":"s1","turn_id":"t1","cwd":"` + dir + `","prompt":"` + long + `\nsecond line stays private"}`,
		`{"hook_event_name":"PreToolUse","session_id":"s1","turn_id":"t1","cwd":"` + dir + `","tool_name":"Bash","tool_input":{"command":"go test ./...","description":"Run tests"}}`,
	}
	var res IngestResult
	for _, payload := range payloads {
		hook, err := DecodeHook(strings.NewReader(payload), "claude-code")
		if err != nil {
			t.Fatal(err)
		}
		if res, err = PersistHook(ctx, s, hook); err != nil {
			t.Fatal(err)
		}
	}
	run, ok, err := s.Swarm(ctx, res.RunID)
	if err != nil || !ok {
		t.Fatalf("run lookup: ok=%v err=%v", ok, err)
	}
	if run.Goal == "Claude Code session" || !strings.HasPrefix(run.Goal, "fix the parser") || len(run.Goal) > 72 || strings.Contains(run.Goal, "second line") {
		t.Fatalf("goal = %q, want bounded first line of the prompt", run.Goal)
	}
	events, err := s.Events(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		raw, _ := json.Marshal(ev.Data)
		if strings.Contains(string(raw), "second line") || strings.Contains(string(raw), "fix the parser") {
			t.Fatalf("prompt leaked into event data: %s", raw)
		}
	}
}
