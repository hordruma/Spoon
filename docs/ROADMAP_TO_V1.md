# Spoon — Roadmap to a Marketable v1

**Status:** working plan, updated 2026-07-30. Complements `IMPLEMENTATION_PLAN.md` (the
original milestone design). This document is grounded in a full assessment of
the shipped code and states, per area, what is *done*, what is *broken*, and what
is *missing* between today and a version that can be marketed honestly.

## Where the project actually is

Every milestone **M1–M8** now has landed slices. The quick-mode battery (CLI
and event-timed desktop window, also reachable in browser serve mode), the
passive collectors, intervention telemetry, the router bandit, the search tool,
the dynamic tool registry, project discovery, and the keyboard shortcuts all
exist in the shipped code.

- **Solid:** the CLI agent loop, provider adapters (Anthropic/OpenAI/OpenRouter/
  Ollama/llama-server), the workspace-confined fs/search/shell/git/test tools,
  the Adiantum-encrypted profile store, the importer + two-axis scoring, and the
  connector hook/MCP sidecar. These are real and tested.
- **Partial:** swarm orchestration lacks worktree isolation and model-driven
  decomposition (item 19); norms are personal, not population-derived; passive
  collection runs on demand rather than on a schedule.
- **Missing:** cross-AT accessibility testing, a docs site and first-run
  onboarding, GUI bundle signing/notarisation, and a live-provider eval mode.

The security assessment's critical and high findings have been fixed (see the
`security:` commit): the `.git` write-to-RCE path, the `.env` key-exfiltration
vector, git option injection, the ungated `push`, and subprocess secret leakage.

## Priority tiers

### P0 — Correctness & safety (all shipped)

These were shipped-but-wrong behaviours; all seven fixes below have landed.

1. **Engine loop has no iteration cap** — a stuck model loops forever, burning
   tokens. Add a max-steps guard and surface it as a fail-loud stop. *(this pass)*
2. **Truncated (`max_tokens`) responses reported as clean completions** — check
   `StopReason` and fail loud on truncation. *(this pass)*
3. **Partial tool-call failure leaves dangling `tool_use` blocks** — append tool
   results for completed calls and an error result for the failed one so the
   transcript stays resumable. *(this pass)*
4. **CLI ignores OS signals** — `cmd/spoon` uses `context.Background()`, so the
   in-loop cancellation check is dead. Wire `signal.NotifyContext`. *(this pass)*
5. **Scheduler silently drops dependency-blocked items** — surface them in a
   `Blocked` lane instead of making them invisible. *(this pass)*
6. **Importer accepts NaN/Inf** — reject non-finite readings so validation
   matches its "fail loudly on out-of-range" promise. *(this pass)*
7. **Store lacks `busy_timeout`** — the GUI and connector hook share one DB;
   add a busy timeout so concurrent access retries rather than erroring. *(this pass)*

### P1 — Honesty (make the UI do what the README says)

8. **Wire the decisions queue to `ApplyWorkItemAction`** (approve/complete,
   send-to-background) instead of the demo stub that crashes on real data.
   *(this pass)*
9. **Display the attention-gate tier** (Observe/Anchor/Structure/Protect) with
   real styling driven by `data-tier`. *(this pass)*
10. **Live refresh** — poll the snapshot so connector activity and agent status
    update without a manual project switch. *(this pass)*
11. **Reconcile the two workspace-mode systems** — **landed**: the visible
    Focus/Split/Overview control now also feeds the backend `WorkspaceMode`, and
    Protect Focus has a real toggle that no longer gets clobbered by max-active.
12. **Feed all attention-gate inputs** — **landed**: `ContextSwitches` (from
    handoffs) and `RiskyActions` (from destructive connector events) are now
    derived in the desktop path with conservative, documented heuristics.
13. **Align the README/docs** to describe the *shipped* milestone, with a clear
    "planned" section for the rest. *(follow-up)*

### P2 — Feature completeness (the remaining milestones)

14. **M4 quick-mode battery** — the Go task-runner protocol (`internal/battery`),
    four raw-capacity tasks (simple/choice RT, forward/backward digit span),
    capacity-scoped scoring, persistence, and a `spoon battery` CLI have
    **landed** — and now the desktop battery *window* too: a stepwise,
    event-timed GUI administration that reuses the same scored tasks via a
    channel-based `Presenter` (`internal/battery/session.go` + GUI bindings).
    Remaining: data-derived norms (M6).
15. **M5 adaptation engine v1** — the four profile-driven adapters
    (verification, initiation, re-anchor, impulsivity-guard) in `internal/adapt`,
    `spoon adapt`, `spoon stats`, and `run --profile` wiring have **landed**;
    the Gate-1 injection-persistence bug they depend on is fixed; and the
    `workload` deployment-value polarity is now unified with `internal/adapt`
    (presence-based need, so the tier engine no longer misses a maximal-
    impairment 0.0). Remaining: outcome/regret telemetry so `spoon stats` can
    answer "is this helping?" (that part is M8), not just show the profile.
16. **Router** — **landed**: a UCB1 bandit (`internal/router`) over
    provider/model candidates with a transparent cost-aware reward, persisted
    per profile scope (store `router_state`), wired into `spoon run --candidate
    id=provider:model[@in/out]` — it selects, the run executes, and the outcome
    (success + summed token cost) is recorded and saved. Remaining: recency
    decay for non-stationary rewards, and surfacing learned stats in `stats`.
17. **M6 passive collectors → recalibration scaffolding.** *Started:* passive
    collectors (`internal/collectors`) derive deployment-axis behavioral proxies
    — error monitoring, attention (context-switching), inhibition (cooldown
    overrides) — from the connector event log and intervention telemetry, and
    `spoon collect` stores them as a `passive_telemetry` assessment. Per §0.1
    these outrank the gamified battery for deployment constructs, so real-world
    behavior recalibrates the deployment estimate. Battery runs now also
    accumulate raw metric samples (`battery_samples`), and `spoon battery
    recalibrate` reports each metric's observed distribution and whether a
    data-derived norm is applied. **Data-derived capacity norms are now wired**
    (`internal/battery/norms.go`): once a task has ≥8 accumulated samples, a
    battery run scores it against derived 10th/90th-percentile bounds instead of
    the placeholder linear ones — guarded by a test proving the defaults exactly
    reproduce the tasks' own output. Remaining: a scheduled/automatic collection
    loop, and population (not just personal) norms.
18. **M8 recalibration loop + regret capture + adaptation-tension surfacing.**
    *Largely landed:* per-run telemetry (interventions + outcomes) is recorded
    and aggregated by `spoon stats`; the impulsivity cooldown now actually fires
    (priority fix) and its **override-vs-honored tension** is paired and surfaced
    ("cooldown tension" in stats). Remaining: the passive-driven recalibration
    loop (shares M6).
19. **Real multi-agent orchestration** — **landed**: a shared `Blackboard` +
    bounded-concurrency `RunSwarm` with fail-loud aggregation
    (`internal/orchestrator/swarm.go`), driven by `spoon swarm` (real sub-agent
    engine loops over the workspace). Synthesis is wired: `spoon swarm` passes
    a real `Synthesizer` that makes one tool-less provider call over the agent
    summaries. Remaining: parallel-edit isolation (worktrees) so agents can
    safely mutate the same files concurrently, and model-driven decomposition
    of a goal into subtasks.
19b. **Importer polarity audit** — MOXO performance-vs-symptom polarity and the
    CNSVS executive-construct axis were **fixed**; a broader pass should confirm
    every template's spared-ness direction against its source instrument.
20. **Connector fidelity** — **landed**: `detectHost` now distinguishes hosts by
    genuinely distinct fields (no more `permission_mode`→codex misattribution),
    Claude Code configs emit only real event names, Codex gets an MCP-server
    config instead of a fabricated hooks file, and the MCP JSON-RPC nits are
    fixed. Remaining: live-testing against each host's actual runtime.

### P3 — Distribution & product polish

21. **Eval harness in CI** — **landed**: a SWE-bench-style harness
    (`internal/eval`, `cmd/spoon-eval`) that runs the engine over task fixtures
    with a scripted provider offline, plus a GitHub Actions CI gate
    (`.github/workflows/ci.yml`: build/vet/test/gofmt + copyleft license gate).
    Remaining: grow the fixture set and add a real-provider mode in CI secrets.
22. **Release engineering** — **landed (CLI)**: a `Makefile` + `scripts/
    build-release.sh` cross-compile the CGO-free CLI for 5 platforms with
    version ldflags; `docs/RELEASING.md` documents the CLI-static / GUI-native
    split. The cross-build had shipped broken because `build-release.sh`
    lacked its executable bit; fixed by marking the script executable.
    Remaining: the 3-runner Wails GUI bundles, signing/notarisation.
23. **Cross-AT accessibility testing** (WebView2 + NVDA/VoiceOver) — flagged as
    a real risk (plan R1) given the clinical/legal audience. *(not started)*
24. **Docs site, onboarding, and a first-run flow** for the desktop app.
25. **Telemetry-free error reporting** and a crash-safe store backup path.

## Test-coverage gaps to close alongside the above

- Engine: ctx cancellation, multi-tool turns, adapter ordering. (Cooldown,
  confirm/halt, inject, `StopMaxTokens`, max-steps, refusal, and
  partial-failure `tool_use` answering are now covered.)
- Providers: retry behaviour, streaming setup/mid-stream error/cancellation.
- Scheduler: dependency handling and cycles.
- Workload: tier-boundary tests.

## Sequencing

P0 and the P1 UI-honesty items land first (this build pass) because they make
the current product correct and truthful. P2 is the bulk of remaining
engineering and should be taken milestone-by-milestone (M4 battery next, since
M5/M6/M8 depend on real profile data). P3 runs in parallel once P2 stabilises.
