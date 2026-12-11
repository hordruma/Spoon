// SPDX-License-Identifier: Apache-2.0
package connectors

import "fmt"

// ClaudeCodeHookEvents is the exact set of hook event names Claude Code emits.
// Generated configurations must not reference any name outside this set; the
// earlier connector shipped invented names ("PermissionRequest", "PostCompact",
// "SubagentStart") that Claude Code never fires.
var ClaudeCodeHookEvents = []string{
	"PreToolUse",
	"PostToolUse",
	"Notification",
	"UserPromptSubmit",
	"Stop",
	"SubagentStop",
	"PreCompact",
	"SessionStart",
	"SessionEnd",
}

// ExampleConfig returns a host-appropriate integration example for the given
// host, reflecting what each engine actually supports. exe is the absolute path
// to the Spoon executable that will be embedded in generated commands.
//
// Per-host reality:
//   - claude-code: a genuine hooks system; emit a real hooks object keyed only
//     by ClaudeCodeHookEvents.
//   - claude-flow: runs on top of Claude Code and reuses the Claude Code hook
//     mechanism, so emit the same hooks object but attributed with
//     --host claude-flow, plus a note explaining the layering.
//   - codex: has no Claude-Code-style hooks.json; its supported integration is
//     as an MCP server, so emit the MCP server configuration instead of a
//     fabricated hooks file.
//   - mcp: the stdio MCP server invocation any MCP host can use.
//   - generic: a plain stdin/stdout description for hosts without a known shape.
func ExampleConfig(host, exe string) (any, error) {
	switch host {
	case "claude-code":
		return claudeCodeHookConfig(hookCommand2(exe, "claude-code")), nil
	case "claude-flow":
		cfg := claudeCodeHookConfig(hookCommand2(exe, "claude-flow"))
		cfg["note"] = "Claude Flow orchestrates Claude Code and reuses its hook system. Register these hooks in the Claude Code settings; --host claude-flow keeps the events attributed to the flow."
		return cfg, nil
	case "codex":
		return codexConfig(exe), nil
	case "mcp":
		return map[string]any{"command": exe, "args": []string{"connector", "mcp"}, "transport": "stdio"}, nil
	case "generic":
		return map[string]any{
			"command": hookCommand2(exe, "generic"),
			"input":   "one JSON hook event on stdin",
			"output":  "one JSON acknowledgement on stdout",
		}, nil
	default:
		return nil, fmt.Errorf("--host must be claude-code, claude-flow, codex, mcp, or generic")
	}
}

// hookCommand2 formats the shell command that runs the Spoon hook sidecar for a
// specific host label. The executable path is quoted so paths with spaces stay
// intact.
func hookCommand2(exe, host string) string {
	return fmt.Sprintf("%q connector hook --host %s", exe, host)
}

// claudeCodeHookConfig builds a valid Claude Code hooks object wiring every real
// hook event to the Spoon sidecar command. Only ClaudeCodeHookEvents appear.
func claudeCodeHookConfig(command string) map[string]any {
	handler := map[string]any{"type": "command", "command": command, "timeout": 10}
	hooks := make(map[string]any, len(ClaudeCodeHookEvents))
	for _, event := range ClaudeCodeHookEvents {
		group := map[string]any{"hooks": []any{handler}}
		// PreToolUse and PostToolUse accept a tool matcher; "*" applies to all.
		if event == "PreToolUse" || event == "PostToolUse" {
			group["matcher"] = "*"
		}
		hooks[event] = []any{group}
	}
	return map[string]any{"hooks": hooks}
}

// codexConfig describes the honest Codex integration: Codex has no hooks.json,
// so Spoon connects as an MCP server declared in Codex's config.toml.
func codexConfig(exe string) map[string]any {
	return map[string]any{
		"host": "codex",
		"note": "Codex has no Claude-Code-style hooks.json. Connect Spoon as an MCP server and call the record_event tool with real lifecycle data.",
		"mcpServer": map[string]any{
			"command":   exe,
			"args":      []string{"connector", "mcp"},
			"transport": "stdio",
		},
		"codexConfigToml": fmt.Sprintf("[mcp_servers.spoon]\ncommand = %q\nargs = [\"connector\", \"mcp\"]", exe),
	}
}
