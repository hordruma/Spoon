// SPDX-License-Identifier: Apache-2.0
// Package connectors adapts external agent lifecycle protocols to Spoon.
package connectors

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type HookEvent struct {
	Host, Event, SessionID, TurnID, CWD, ToolName string
	Raw                                           map[string]any
}

func DecodeHook(r io.Reader, host string) (HookEvent, error) {
	dec := json.NewDecoder(io.LimitReader(r, 4<<20))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return HookEvent{}, fmt.Errorf("decode hook input: %w", err)
	}
	if host == "" || host == "auto" {
		host = detectHost(raw)
	}
	return HookEvent{Host: host, Event: stringField(raw, "hook_event_name", "event", "type"), SessionID: stringField(raw, "session_id", "sessionId"), TurnID: stringField(raw, "turn_id", "turnId"), CWD: stringField(raw, "cwd", "project_dir"), ToolName: stringField(raw, "tool_name", "toolName"), Raw: raw}, nil
}

// HookOutput builds the response Spoon writes back on stdout, shaped to the
// contract each host actually honors. It never invents fields for hosts that
// have no defined hook-response shape, and it stays silent (a bare continue)
// when there is no context — a recorder that narrates every tool call is
// noise, not support.
func HookOutput(event HookEvent, context string) map[string]any {
	context = strings.TrimSpace(context)
	switch event.Host {
	case "claude-code":
		if context == "" {
			return map[string]any{"continue": true}
		}
		// Claude Code reads hookSpecificOutput.additionalContext only for the
		// SessionStart and UserPromptSubmit events; every other event surfaces
		// text through the top-level systemMessage field.
		if event.Event == "SessionStart" || event.Event == "UserPromptSubmit" {
			return map[string]any{"continue": true, "hookSpecificOutput": map[string]any{"hookEventName": event.Event, "additionalContext": context}}
		}
		return map[string]any{"continue": true, "systemMessage": context}
	case "claude-flow", "ruflo":
		if context == "" {
			return map[string]any{"continue": true, "source": "spoon"}
		}
		return map[string]any{"continue": true, "context": context, "source": "spoon"}
	default:
		// Codex and generic hosts have no Claude-Code-style hook-response
		// contract (Codex discards notify output entirely), so return a neutral
		// acknowledgement rather than a Claude-Code-shaped payload.
		if context == "" {
			return map[string]any{"continue": true}
		}
		return map[string]any{"continue": true, "context": context}
	}
}

// SupportContext primes the host once, at session start. Every other event is
// recorded silently: repeating a static banner on each prompt or tool call
// adds tokens and terminal noise without adding support.
func SupportContext(event HookEvent) string {
	if event.Event != "SessionStart" {
		return ""
	}
	parts := []string{"Spoon sidecar is active."}
	if event.CWD != "" {
		parts = append(parts, "Workspace: "+event.CWD+".")
	}
	parts = append(parts, "Preserve task difficulty; offload coordination with explicit next actions, handoffs, and verification checkpoints.")
	parts = append(parts, "Keep the foreground project boundary visible and let safe autonomous work remain in background lanes.")
	return strings.Join(parts, " ")
}

// detectHost infers the originating host from a decoded hook payload using
// fields that genuinely differ between the supported engines. When nothing is
// conclusive it returns "generic" rather than guessing, so downstream evidence
// stays honestly attributed.
//
// Rules, checked in order:
//
//  1. Claude Flow wraps Claude Code but tags its notifications with an explicit
//     source/host marker containing "flow" (or "ruflo"). Because a wrapped
//     payload otherwise looks exactly like Claude Code, this explicit marker is
//     checked first.
//  2. Codex (the OpenAI Codex CLI) has no Claude-Code-style hooks.json. Its only
//     lifecycle callback is the `notify` program, which receives a JSON object
//     whose "type" is a hyphenated event such as "agent-turn-complete" and whose
//     keys are hyphenated ("turn-id", "input-messages", "last-assistant-message").
//     Those hyphenated keys are the Codex signal.
//  3. Claude Code hook payloads always carry "hook_event_name" plus fields that
//     are specific to Claude Code: "transcript_path" (present on every hook) and,
//     for interactive tool hooks, "permission_mode". Either of those Claude-Code-
//     specific fields identifies Claude Code. NOTE: "permission_mode" is a Claude
//     Code field, not a Codex field, so a payload carrying it is never Codex even
//     when it also carries "model".
//  4. Anything else degrades to "generic".
func detectHost(raw map[string]any) string {
	if v := stringField(raw, "source", "host"); strings.Contains(strings.ToLower(v), "flow") || strings.Contains(strings.ToLower(v), "ruflo") {
		return "claude-flow"
	}
	if isCodexPayload(raw) {
		return "codex"
	}
	if _, ok := raw["permission_mode"]; ok {
		return "claude-code"
	}
	if _, ok := raw["transcript_path"]; ok {
		return "claude-code"
	}
	return "generic"
}

// isCodexPayload reports whether raw carries the hyphenated markers that only a
// Codex `notify` JSON object uses. Codex event types and keys are hyphenated,
// which never collides with Claude Code's snake_case hook payloads.
func isCodexPayload(raw map[string]any) bool {
	if t := stringField(raw, "type"); strings.HasPrefix(t, "agent-turn-") {
		return true
	}
	for _, key := range []string{"turn-id", "input-messages", "last-assistant-message"} {
		if _, ok := raw[key]; ok {
			return true
		}
	}
	return false
}
func stringField(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := raw[key].(string); ok {
			return value
		}
	}
	return ""
}
