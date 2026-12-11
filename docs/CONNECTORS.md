# Real connector setup

Spoon accepts lifecycle events from coding engines and persists them in the
same encrypted profile database used by the desktop app. Projects, swarm runs,
work items, connector health, and evidence are projections of those stored
events. The desktop does not create sample projects or simulated agent runs.

Each host is wired to the integration mechanism it actually supports. Spoon does
not fabricate a hooks system for hosts that have none, and it never emits hook
event names that a host does not really fire.

`spoon connector example` generates configuration for five hosts:
`claude-code`, `claude-flow`, `codex`, `mcp`, and `generic`.

Stored events are stamped with the profile named by the `SPOON_PROFILE`
environment variable (default `reference`).

## Claude Code hooks

Claude Code has a genuine hook system. Spoon wires to the events Claude Code
actually emits:

`PreToolUse`, `PostToolUse`, `Notification`, `UserPromptSubmit`, `Stop`,
`SubagentStop`, `PreCompact`, `SessionStart`, `SessionEnd`.

Generate the hook object with:

```powershell
spoon connector example --host claude-code
```

Merge the printed `hooks` object into the project's Claude Code settings
(`.claude/settings.json`). Each command receives Claude Code's real hook payload
on standard input. Spoon stores the event silently and answers with a bare
`{"continue": true}`; the one exception is `SessionStart`, which primes the host
once through `hookSpecificOutput.additionalContext`. A recorder that narrated
every tool call would be noise, so it doesn't.

Host detection is automatic (`--host auto`), but passing `--host claude-code`
explicitly keeps connector health and evidence attributable.

## Codex

The OpenAI Codex CLI has no Claude-Code-style `hooks.json`. Its supported
integration is as an MCP server declared in `~/.codex/config.toml`. Generate the
configuration with:

```powershell
spoon connector example --host codex
```

This prints the MCP server invocation plus a ready-to-paste `[mcp_servers.spoon]`
block. Codex then reaches Spoon through the `record_event` MCP tool (see below);
it must send real lifecycle data before it appears as connected. Spoon does not
ship a Codex `hooks.json`, because Codex would not read one.

## Claude Flow

Claude Flow orchestrates Claude Code and reuses Claude Code's hook mechanism, so
it wires through the same hooks. Generate its configuration with:

```powershell
spoon connector example --host claude-flow
```

Register the printed `hooks` object in the Claude Code settings; `--host
claude-flow` keeps the resulting events attributed to the flow rather than to a
bare Claude Code session.

## MCP connector

Any MCP-capable host (including Codex) can start Spoon over standard I/O.
Generate the server declaration for your host's config with:

```powershell
spoon connector example --host mcp
```

The server exposes `assess_load` and the persisted `record_event` tool, answers
`ping` with `{}`, and returns JSON-RPC-compliant errors (parse errors carry
`"id": null`). A host must call `record_event` with its actual lifecycle data
before it appears as connected in the desktop interface.

## Verify the event path

Inspect recent records from the desktop database:

```powershell
spoon connector status --limit 20
```

For an isolated verification database, pass the same `--db` path to `hook`,
`mcp`, and `status` — or set `SPOON_DB_PATH`, which those commands honor as
well (`--db` wins when both are given). Spoon never reports a connector as
receiving unless a real event from that source exists in the selected database.

Only selected evidence fields are stored: command, bounded output, exit code,
tool name, an explicit host-provided summary, identifiers, and workspace
metadata. User prompts, complete host hook payloads, and transcripts are not
copied into Spoon.
