# Spoon

Spoon is a cognitive-profile-aware coding agent that lives in your terminal.
It runs an interactive session much like other terminal coding agents, and
adds what they lack: scaffolding derived from a real cognitive profile, a
learned router across models, sub-agent swarms, resumable sessions in an
encrypted store, and connectors so it can ride alongside Claude Code or Codex
instead of replacing them.

Providers: DeepSeek (default), Anthropic, OpenAI, OpenRouter, Ollama and
llama-server. Tools: workspace-confined filesystem, search, shell, Git and a
test runner. Everything is one static Go binary.

## Quickstart

```bash
export DEEPSEEK_API_KEY="..."      # or put it in <workspace>/.env
go build -o bin/spoon ./cmd/spoon
./bin/spoon                        # opens the interactive session in the current directory
```

With no `--model`, DeepSeek defaults to `deepseek-flash` and Anthropic to
`claude-sonnet-5`; other providers need an explicit `--model`. Local servers
need no key: `--provider ollama` targets `http://localhost:11434/v1`,
`--provider llama-server` targets `http://localhost:8080/v1`.

## The interactive session

`spoon` (or `spoon chat`) opens a full-screen session: a streaming transcript,
tool calls and their results as inline cards, and the risk gate as an in-place
prompt. When a profile is active, the adapters that scaffold the session are
named in the banner and every intervention shows in the transcript as it fires.

```
spoon                                  # this directory, default profile if one exists
spoon --profile reference              # scaffold with a specific profile
spoon --provider ollama --model qwen3.5:9b-16k
spoon --resume chat-1789934718         # continue a saved session
spoon -y                               # approve every gated action (non-interactive habit; use with care)
```

Keys: Enter sends, ctrl+j inserts a newline, Esc cancels the running turn,
PgUp/PgDn scroll, ctrl+c twice quits. At a gate: `y` approves, `n` declines,
`a` approves and stops asking for the rest of the session.

Slash commands:

| command | what it does |
|---|---|
| `/model <id>`, `/provider <name>`, `/tokens <n>` | switch model, provider, or output budget for the next turn |
| `/yes` | toggle auto-approval of gated actions |
| `/profile` | the profile and the scaffolds active this session |
| `/tools` | the tools the model can call |
| `/status` | steps, tokens, model |
| `/sessions`, `/resume <id>` | list saved sessions and continue one |
| `/clear` | start a new session (the current one is saved) |
| `/help`, `/quit` | |

Sessions persist in the encrypted profile store, so `/resume` and `--resume`
work across restarts. The session picks the `reference` profile (or
`SPOON_PROFILE`) automatically when it exists; otherwise it runs unscaffolded.

## One-shot runs

`spoon run` executes a single task and exits, which suits scripts and CI:

```bash
spoon run "inspect this repository and explain the failing tests"
spoon run --provider anthropic --profile reference "refactor the parser"
spoon run --provider ollama --model qwen3.5:9b-16k --yes "add tests for the parser"
```

Shell commands and other high-risk actions require an interactive
confirmation; `--yes` deliberately opts into approving every gate. Spoon also
loads `<workspace>/.env`; variables already in the environment win, and secret
values are never printed. `--max-tokens` defaults to 16384 for hosted APIs and
65536 for Ollama and llama-server.

Small local models get extra help: an unknown tool name is answered with the
real tool list instead of aborting, a reply cut off at the output limit is
asked to continue (twice, then it fails loud), a length stop that is really the
server's context window reports that with the fix (raise Ollama's `num_ctx`),
and a model that ends its first turn without acting is nudged once.

## Cognitive profile and adaptation

Profiles are stored in an Adiantum-encrypted SQLite database whose key lives in
the operating-system credential manager:

```bash
spoon profile create reference --name "Reference"
spoon profile templates
spoon profile import report.json --profile reference --assessment brief-2026
spoon profile show reference
spoon stats reference            # capacity vs deployment, active adapters, recent adaptation activity
spoon adapt reference            # preview which adapters are active and why
```

Guided imports support CNSVS, MOXO, WCST, CAARS, BRIEF-A, WAIS-IV Digit Span,
Sheehan Disability Scale, and normalized generic readings. Ready-to-edit
report files live in [`docs/examples/`](docs/examples/). `SPOON_DB_PATH`
relocates the database.

Adaptations are driven by the profile's *deployment*-axis readings and stay
out of the way of strong machinery (IMPLEMENTATION_PLAN §0.2): a
**verification** prime for high error-monitoring support, a smallest-first-step
**initiation** prompt, drift-triggered **re-anchoring** for working memory, and
a neutral **cooldown** before destructive actions. Both prompts tell the model
to act in the same turn, which keeps small models from narrating a step and
stopping. Spoon never nudges emotional state; friction is added only at the
irreversible-action boundary (§0.4).

`spoon collect <profile>` folds real-world behaviour back into the profile from
the connector event log and intervention telemetry. `spoon stats` shows the
capacity-vs-deployment split and summarises recent adaptation activity from
both one-shot runs and interactive sessions.

### Quick-mode battery

```bash
spoon battery list
spoon battery run --profile reference --assessment battery-2026 --json
```

The battery only ever writes **capacity-axis** readings tagged
`gamified_battery`; passive telemetry and self-report always outrank it for
deployment constructs (see [`docs/IMPLEMENTATION_PLAN.md`](docs/IMPLEMENTATION_PLAN.md) §0.1).

## Dynamic tool registry

Core tools (fs, git, search, shell, test) are always exposed. Additional tools
can register as *deferred* via `engine.RegisterDeferredTool`: their schemas
stay out of the request until the model resolves them through the `find_tool`
meta-tool or calls them by name. Tools may declare capability keywords; the
registry uses them for resolution and to detect conflicts, which are never
resolved silently:

```bash
spoon tools            # active tier, deferred tier, conflicts
spoon tools --json
```

## Multi-agent swarm

```bash
spoon swarm --task "add tests for the parser" --task "profile the hot loop"
spoon swarm --goal "harden the auth flow" --agents 3 --concurrency 3
```

Each sub-agent posts its final summary to a shared blackboard, synthesised at
the end by one tool-less model pass. Sub-agents share the workspace, so the
default `--concurrency` is 1. A failing sub-agent surfaces without cancelling
its siblings.

## Model routing

```bash
spoon run --db profile.db \
  --candidate flash=deepseek:deepseek-flash@0.14/0.28 \
  --candidate local=ollama:qwen3.5:9b-16k "refactor the parser"
```

A bandit selects a candidate, the run executes on it, and the outcome (success
plus token cost) is persisted so later runs improve. Learned per profile scope;
the selection never silently retries on failure (§0.8).

## Sidecar connectors

Spoon can augment Claude Code, Claude Flow or Codex instead of running as the
primary agent: `spoon connector hook` adapts lifecycle JSON from each host and
`spoon connector mcp` exposes Spoon as a local STDIO MCP server. Connected
sessions appear in the store with the prompt's first line as their goal;
sessions that stop reporting for 30 minutes are shown as stale. See
[`docs/CONNECTORS.md`](docs/CONNECTORS.md).

## Evaluation & release

`go run ./cmd/spoon-eval` runs a SWE-bench-style harness over task fixtures with
a scripted provider (offline). `make build` builds host binaries into `bin/`;
`make release` cross-compiles the CGO-free CLI for all platforms; see
[`docs/RELEASING.md`](docs/RELEASING.md). CI gates build/vet/test/gofmt and
blocks copyleft dependencies.

## Development

```bash
go test ./...
go vet ./...
go build ./cmd/spoon
```

The architecture and milestone sequence are documented in
[`docs/IMPLEMENTATION_PLAN.md`](docs/IMPLEMENTATION_PLAN.md).
