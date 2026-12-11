# Spoon — Master Implementation Plan

**Status:** Draft v1 (planning) · derived from Spoon PRD v0.1
**Companion doc:** the PRD (source of requirements). This plan is *how* we build it.

> **Target profile archetype.** Spoon is designed around a common executive-function
> **capacity-vs-deployment dissociation** seen in high-capacity ADHD profiles: strong raw
> cognitive *machinery* (working-memory span and processing speed) paired with real-world
> *executive-deployment* friction (initiation, task monitoring, and drift recovery under load,
> as measured on instruments such as BRIEF-A or CAARS). This archetype is used throughout as
> the worked example, and it drives several settled design decisions below. Spoon must **get
> out of the way** of strong machinery and **scaffold deployment** — not hand-hold memory it
> doesn't need.

---

## 0. Settled decisions (locked in this planning cycle)

These are decided; the rest of the plan assumes them.

1. **Source-provenance reweighting** (departs from PRD §13 order, user-approved 2026-07-10).
   Effective dimension value precedence: `clinical_report` / `manual_override` on top → then,
   for **executive / attention / initiation / regulation** constructs, **passive telemetry +
   self-report outrank the gamified battery** → the battery stays authoritative only for the
   raw-*capacity* constructs it measures validly (WM span, processing speed, reaction time).
   Every score is tagged **capacity vs deployment**; a strong battery score must never suppress
   support that real-world signal says is needed.
2. **Two-axis dimension model:** every construct is modelled on a **capacity** axis and a
   **deployment/regulation** axis. Adaptations fire off the *deployment* axis; the *capacity*
   axis decides how much to remove chrome / get out of the way.
3. **Verification / error-catching is the highest-value adaptation** for high task-monitoring need:
   an automatic pre-commit / pre-approve self-check that surfaces the actual risky lines, with
   the router's self-judge pass defaulted **on** for high-error-monitoring-support profiles.
4. **Emotional handling = neutral friction at the irreversible-action boundary ONLY.**
   Never a "you seem upset, take a break / calm down" nudge — for many ADHD users anger is
   self-motivation fuel; interrupting it is patronising and counterproductive. The "emotional
   adapter" collapses into the impulsivity/hyper-reactivity guard.
5. **Recap is drift-triggered, not ambient.** `recap_verbosity` is strictly derived from the
   *deployment* WM axis; suppress per-response recap for high-capacity users, fire a light
   re-anchor only on detected drift / interruption / context-switch.
6. **cgo-free by default → clean cross-compile** (see §2). The CLI is a single static binary
   per platform. The **GUI is the one exception** (Wails needs cgo + per-OS webview) — treated
   as a separate distribution story.
7. **Multi-agent, coordinated in-process (NOT distributed).** Spoon is multi-agent — an
   **orchestrator spawns/coordinates parallel sub-agents** (target shape TBD, see §3.10). This
   is an instrument of the profile thesis: decompose → fan out the boring sub-tasks → synthesise
   = executive-load offload for high-capacity, deployment-constrained profiles. Coordination is **local/in-process**: a
   **shared blackboard** (state ledger + shared memory), an in-process **event bus** for
   inter-agent messaging, and a **pure-Go HNSW** shared-memory index (cgo-free; not sqlite-vec).
   Many agents ≠ many machines → **still not Kafka**; still a single-user local binary. The
   foundation is unchanged: one solid agent loop first, then orchestration spawns instances of it.
   Cost acknowledged: more tokens, non-determinism, harder debugging, router must route across agents.
8. **Fail loud and stop** (PRD §12.5): no silent retry/fallback/provider-switch.
9. **Licence Apache-2.0**; CI gate blocks GPL/copyleft ingress (PEBL designs are prior-art
   references only — never copy its GPL code).

---

## 1. Verified technology stack

All choices verified in this cycle (early 2026). **The entire non-GUI stack is cgo-free**, so
`GOOS=windows/darwin/linux go build` from one machine "just works" for the CLI.

### Model providers (`internal/providers`)
| Provider | Package | Notes |
|---|---|---|
| Anthropic | `github.com/anthropics/anthropic-sdk-go` (official) | `tool_use`/`tool_result` blocks; streaming |
| OpenAI | `github.com/openai/openai-go/v3` (official, note **/v3**) | `tool_calls`; streaming accumulator |
| Google Gemini | `google.golang.org/genai` (official; **not** the deprecated `generative-ai-go`) | `FunctionDeclaration` |
| OpenRouter | OpenAI SDK pointed at `https://openrouter.ai/api/v1` | drop-in OpenAI-compatible; confirmed |
| Ollama (local) | `github.com/ollama/ollama/api` (official in-repo) | streaming callback |
| llama.cpp (local) | run `llama-server`, talk to its OpenAI-compat endpoint via the OpenAI SDK | no cgo; avoid in-process bindings |

**Cross-provider gotcha (load-bearing):** tool-call wire formats don't align — Anthropic uses
`tool_use` content blocks with pre-parsed `input`; OpenAI-style APIs use a `tool_calls` array
with **arguments as a JSON string** (fragmented across streaming deltas). Local models may emit
malformed/partial JSON or narrate calls in prose. → **Define one provider-neutral internal
tool-call representation with per-provider adapters at the edge**, tolerant parsing + schema
re-prompt, and a text/ReAct fallback for weak local models.

### Storage + crypto (`internal/profile/store`) — 100% cgo-free
- **Encrypted SQLite:** `github.com/ncruces/go-sqlite3` + its **`adiantum` encryption VFS**
  (SQLite compiled to WASM, run under pure-Go `wazero`; whole-file encryption in 4 KiB blocks,
  Argon2id-derived 256-bit key). Cross-compiles trivially; real encryption at rest; no cgo.
  - *Fallback:* `modernc.org/sqlite` (pure-Go) + app-layer AEAD on sensitive columns — more code.
  - *Rejected:* `mattn/go-sqlite3`+SQLCipher and the "pure-Go SQLCipher" drivers — **all cgo**,
    break cross-compile. (Only choose these if SQLCipher *file-format interop* is a hard req.)
- **Keychain:** `github.com/zalando/go-keyring` — cgo-free, covers macOS Keychain / Windows
  Credential Manager / Linux Secret Service. (`99designs/keyring` has more backends but its
  macOS path pulls cgo.) Caveat: Linux needs a running Secret Service (fine for desktop; graceful
  error path needed for headless).
- **Export-file crypto:** `golang.org/x/crypto/argon2` (`argon2.IDKey`) → key, sealed with
  `golang.org/x/crypto/chacha20poly1305` **XChaCha20-Poly1305** (192-bit random nonce, reuse-safe).
  Store salt + Argon2 params in the file header.

### Agent tools (`internal/tools`) — cgo-free
- **Git:** **hybrid** — `github.com/go-git/go-git` (pure-Go) for reads/common ops
  (status, diff, commit, branch, log, force-push via `+`/`Force`); **exec system `git`** for
  what go-git lacks faithfully (**merge is FF-only, rebase not implemented, non-FF pull**).
  Detect git on PATH; degrade gracefully.
- **Diff:** `github.com/aymanbagabas/go-udiff` (maintained successor to `hexops/gotextdiff`;
  gopls-lineage unified diffs). Avoid `sergi/go-diff` (not unified; flagged unreliable).
- **Shell/streaming:** stdlib `os/exec` + goroutine-per-stream as the default; **`github.com/
  aymanbagabas/go-pty`** (Unix PTY + Windows ConPTY, cgo-free) only for the interactive/TTY subset.
  ConPTY needs Windows 10 1809+.
- **Eval suite (§16):** **don't adopt SWE-bench wholesale** (Python-repo-specific). Build a
  **light custom Docker harness** borrowing SWE-bench's **FAIL_TO_PASS / PASS_TO_PASS gating**:
  ~20–50 curated real issue→patch tasks (incl. Go repos), per-task Docker image pinned pre-fix +
  the repo's own test command; agent produces patch → `git apply` → re-run tests → pass/fail.
  Reference **Multi-SWE-bench** (has Go) for task design. Cache images hard; small deterministic
  subset per-PR, full set nightly.

### GUI (`cmd/spoon-gui`, `internal/ui/gui`) — **the cgo / cross-compile exception**
- **Wails v2** (v3 still alpha) — Go backend + system webview (WebView2 / WebKitGTK).
- **Hard reality (changes the CI + distribution story):**
  - **No single-machine cross-compile.** macOS **cannot** be cross-compiled (Apple restriction +
    code-signing/notarisation must run on macOS). Linux is effectively native-only (WebKitGTK cgo,
    dynamically linked). Only Windows cross-compiles (from Linux, static, WebView2 is a runtime dep).
  - → **CI needs 3 native runners** (`windows-latest`, `macos-latest`, `ubuntu`) + optional
    linux-arm64. Architect for this; do not assume fan-out from one box.
  - **The GUI is not a single static binary** on macOS/Linux (cgo + webview runtime deps). CLI
    static per platform; GUI = platform-native bundle.
- **Battery RT timing — trustworthy if done right:** capture RT **entirely in the frontend**
  (stimulus onset in a `requestAnimationFrame` paint callback; response via `event.timeStamp`,
  same `performance.now()` timebase — don't restamp in the handler). **Enable cross-origin
  isolation (COOP/COEP)** to unlock 5 µs timers. **Keep Go out of the measurement loop** (IPC
  latency would corrupt it) — Go owns orchestration, randomisation, persistence, results integrity.
  Log frame diagnostics to flag/exclude anomalous trials; **validate Linux rAF timing** (known
  weaker). Clamping is *not* the limiter — display/input jitter is.
- **Accessibility is the sleeper risk.** WebView2 screen-reader support (NVDA/JAWS) is fragile and
  version-dependent (improving in NVDA 2025.2+); Linux WebKitGTK has a startup-focus bug; macOS
  VoiceOver is the best of the three. `prefers-reduced-motion/contrast/color-scheme` are CSS media
  queries the frontend must implement (no Wails API guarantees propagation). **Budget real
  cross-AT testing early** given the clinical/legal context — this is the biggest Wails risk, not timing.

### Core / cross-cutting
- **CLI framework:** `github.com/spf13/cobra` (subcommand tree fits `spoon profile/adapt/stats/...`).
- **Retrieval (optional, later):** pluggable interface; lexical/agentic search first; optional
  pure-Go HNSW (`github.com/coder/hnsw`) behind it for semantic recall — cgo-free.
- **Event bus:** in-process pub/sub over Go channels → persists to `events` table.

---

## 2. Repo scaffold

Module path: `github.com/hordruma/spoon` (adjust to final org). Realises PRD §12.1:

```
spoon/
  cmd/
    spoon/                 # CLI entrypoint (cobra)
    spoon-gui/             # Wails GUI entrypoint (thin shell)
  internal/
    engine/                # agent loop, Provider/Tool/Adapter interfaces, StepDirective, session
      router/  -> NOTE: lives at internal/router (peer subsystem), see §3.6
    providers/{anthropic,openai,openrouter,ollama,shared}/
    tools/{fs,shell,git,test,repocontext}/
    profile/
      battery/             # Go-side task runners (own timing/scoring); GUI renders against protocol
      importer/            # CNSVS, MOXO, WCST, CAARS, BRIEF-A, WAIS-DigitSpan, Sheehan + generic
      passive/             # background signal collectors -> event bus
      store/               # ncruces/go-sqlite3 + adiantum; repositories; migrations; export/import
      scoring/             # two-axis dimension model, provenance-aware effective value
    adapt/{workingmemory,initiation,attention,impulsivity,verification,shared,stats}/
    router/                # personalised contextual bandit (see §3.6)
    events/                # in-process event bus (pub-sub)
    orchestrator/          # multi-agent: spawn/coordinate parallel sub-agents (see §3.10)
    memory/                # shared cross-agent semantic memory (pure-Go HNSW, cgo-free)
    session/               # state-ledger management (the in-process blackboard surface)
    ui/{cli,gui}/
  pkg/                     # external/plugin-facing
  eval/                    # SWE-bench-style harness + curated tasks + Dockerfiles
  docs/
```

---

## 3. Per-subsystem plans (condensed)

### 3.1 Engine & agent loop (`internal/engine`, `internal/session`)
- Central interfaces per PRD §12.2, tightened: `Provider`, `Tool` (+ `RiskLevel`), `Adapter`
  (`BeforeStep`/`AfterStep` → `StepDirective`). Registry so tools/adapters are plugin-style.
- Loop (§12.3): load profile+state → BeforeStep adapters in priority order
  (**verification/impulsivity → pacing → initiation → recap**; short-circuit allowed for
  confirmation) → provider call → risk-scored tool exec (adapters may intercept) → AfterStep
  (update ledger, emit events) → loop/pause per pacing directive.
- **Fail-loud:** halt step, surface real error, preserve ledger, no silent retry.
- Concurrency: parallel tool calls, `context` cancellation, background telemetry goroutines feed
  the event bus.
- **State ledger = the in-process blackboard**: a clean shared-state interface read/written by the
  loop, adapters, and collectors.
- *Tasks:* interfaces → loop skeleton → registry → session/ledger → fail-loud semantics → event
  bus wiring. **Foundation; everything depends on it.**

### 3.2 Providers (`internal/providers`) — see stack §1
- Provider-neutral tool-call model + per-provider adapters; streaming; model+cost/token metadata
  (feeds router); per-session/per-task model selection; keys via keychain seam. Fixtures/httptest
  per provider (no live calls in CI).

### 3.3 Tools (`internal/tools`) — see stack §1
- `fs` (read/write/edit + go-udiff preview), `shell` (os/exec streaming; go-pty for TTY),
  `git` (hybrid), `test` (detect + run per-ecosystem, surface failures), `repocontext`
  (pluggable retrieval; lexical first). **RiskLevel taxonomy** (low/med/high/destructive) maps
  git/fs/shell ops → the input for the impulsivity + verification adapters. Sandboxed temp-dir tests.

### 3.4 Cognitive Profile Engine (`internal/profile`)
- **Two-axis dimension model** + provenance-aware effective value (decision §0.1, §0.2).
- **Battery** (Go owns timing/scoring; GUI renders against a task-runner protocol): Signal Watch,
  Storm Mode, Sequence Recall, Shifting Rule (Berg), Reflex Tap, Don't Tap That (+Distraction),
  Reflective Check-in — built on **open academic paradigms only** (§5.2). **Scoped to capacity
  constructs** where clinic-style measurement is valid; attention/executive lean on passive +
  self-report.
- **Importer:** guided templates for CNSVS, MOXO d-CPT, WCST, CAARS (S:L+O:L), BRIEF-A (self+
  informant), WAIS-IV Digit Span, and Sheehan Disability Scale. Manual-entry/guided (report tables are chart-images → no PDF auto-scrape). Each maps to
  the two-axis model with correct capacity/deployment tagging.
- **Passive collectors:** reorient-request freq (WM-deployment), time-to-first-action (initiation),
  session-length-before-dropoff (attention), risky-approve-without-pause vs undo (impulsivity),
  mid-task pivot (flexibility — disambiguate creative-pivot vs thrash). Emit to event bus.
- **Flexibility nuance baked in:** do not collapse to one score — reactive/imposed switching can be
  impaired while creative pivoting is a strength; never label "inflexible thinker."
- *Sequence:* store + importer first (M3) → Quick battery (M4) → full battery + passive (M6).

### 3.5 Adaptation Engine (`internal/adapt`)
- Adapters implement `Adapter`; read *deployment*-axis scores + thresholds; emit `StepDirective`s;
  emit events. **Priority order & tension-surfacing** (§6.5): when low-initiation ("just start")
  conflicts with high-impulsivity (add friction), surface the tension rather than silently pick.
- **v1 adapters, ordered by deployment-support priority:**
  1. **verification** (NEW/elevated) — pre-commit/approve self-check; surface risky lines; default
     router self-judge on. *Highest value.*
  2. **initiation** — auto-decompose + pre-stage first micro-step, extended to **finishing**
     (completion tracking + ~80%-done anti-abandonment nudge).
  3. **attention** — complexity/load-triggered throttling (one-thing-at-a-time, interruption
     protection, hyperfocus guard), not fixed-clock pacing.
  4. **impulsivity/hyper-reactivity** — friction = f(impulsivity, RiskLevel); re-type + cooldown
     for high-impulsivity destructive ops; **neutral framing only** (decision §0.4); regret
     feedback raises friction.
  5. **workingmemory** — **drift-triggered re-anchor**, ambient recap suppressed; `recap_verbosity`
     score-derived (decision §0.5).
- **Settings surface:** `spoon adapt show/set <adapter> <key> <value>`, global `spoon adapt off`;
  thresholds in `adaptation_settings`; user overrides win; defaults derived from profile.
- **Stats dashboards** (`spoon stats`): per-adapter "is this helping" queries over `events`.
- *Phase 3 / M5; depends on engine + profile store.*

### 3.6 Model Router (`internal/router`) — **plan complete**
- Personalised single-user reliability-aware **UCB1 contextual bandit** (PRD §12.4).
  Folded signature `(task_regime, info_completeness, risk)` = 63 cells; action = model choice
  (or gated `skip`). Exact §12.4 scoring + defaults (`explore_init 1.4`, `half_life 50`,
  `floor 0.5`, `reliability_weight 0.5`); zero-visit = must-try with cold-start tier ordering.
  Reward = local proxies (`w_quality 1.0, w_cost 0.3, w_retry 0.15`), optional opt-in self-judge.
- **Decision-token attribution** binds signature+action across the before(`Select`)/after(`Record`)
  split; Welford online updates; `routing_policy` table via the storage seam. **Fail-loud:** on
  provider failure → `failure_count++`, reward≈0, **no auto re-select**.
- Placement: `internal/router` (peer subsystem the loop consults). *Full sub-plan already produced.*

### 3.7 Storage / privacy (`internal/profile/store`) — see stack §1
- Full §13 schema + `routing_policy`; repositories per aggregate; migrations/versioning.
- Encryption at rest (adiantum) + keychain key; passphrase export/import (argon2id + XChaCha20).
- Privacy separation: profile data vs optional **opt-in** anon usage telemetry (never mixed);
  sensitive-health-data treatment for imported clinical data + export warning.

### 3.8 GUI (`cmd/spoon-gui`, `internal/ui/gui`) — see stack §1
- Thin Wails shell over the same engine; `internal/ui/gui` view-models (logic in Go).
- **Profile-driven presentation layer:** Go computes a `GUIPresentationProfile` (sibling to
  StepDirectives) off the **deployment** axis (what to scaffold) + **capacity** axis (how much
  chrome to remove); frontend renders it, never computes profile→UI mapping. Visible + overridable;
  full revert on `spoon adapt off`; OS a11y settings can override. Battery *measurement* untouched
  by presentation adaptation (only its non-measurement chrome + reduce-motion/contrast).
- Battery frontend renders against the Go task-runner protocol; **frontend-only RT capture** (§1).
- macOS accessibility emphasis; Windows/Linux a11y parity flagged as risk.

### 3.10 Orchestration / multi-agent (`internal/orchestrator`, `internal/memory`)
- An **orchestrator** decomposes a task and spawns/coordinates parallel sub-agents, each running an
  instance of the core engine loop (§3.1) with its own context, synthesising results back. Target
  shape TBD (fan-out vs role-swarm vs configurable topologies — open decision).
- **Coordination surfaces:** the state-ledger **blackboard** (shared read/write state), the
  in-process **event bus** (inter-agent messaging), and **`internal/memory`** — a shared
  cross-agent semantic store (pure-Go HNSW, cgo-free) for recall of prior decisions/context.
- **Profile tie-in:** parallel decomposition/execution IS the initiation+finishing scaffold for
  deployment-constrained profiles — the swarm grinds the boring middle. The router routes *across agents*, not
  just models. **Fail-loud** still holds: a failed sub-agent surfaces, doesn't silently retry.
- *Depends on a solid single engine loop (M1) first; orchestration layers on top (target ~M2–M3).*

### 3.9 Delivery / cross-cutting (`eval/`, CI, build)
- Build: CLI = `CGO_ENABLED=0` static cross-compile; **GUI = 3 native runners** (win/mac/linux)
  + optional linux-arm64; Taskfile/mage.
- CI: GitHub Actions matrix, golangci-lint, unit + integration (fixtures), **license gate**
  (block GPL ingress), eval subset per-PR / full nightly, GUI build verify per-OS, release artifacts.
- Testing layers: unit (per pkg) → integration (engine+providers+tools, recorded fixtures) →
  capability eval (SWE-bench-style) → timing-sensitive battery/GUI tests.

---

## 4. Cross-subsystem dependency graph & critical path

```
                          ┌─────────────────────────────────────────┐
                          │  events (bus)      storage (store+crypto) │  ← cgo-free foundations
                          └───────────────┬─────────────────┬────────┘
                                          │                 │
                     ┌────────────────────▼───┐        ┌────▼───────────────┐
   providers ───────►│      ENGINE + loop     │◄───────│  session/ledger    │
   (tool-call norm)  │  interfaces, registry, │        │  (blackboard)      │
        ▲            │  fail-loud, StepDirective│       └────────────────────┘
        │            └───┬───────────┬─────────┘
   tools (fs/shell/      │           │
   git/test, RiskLevel)──┘           │
                                     ▼
                          ┌──────────────────────┐     ┌───────────────────┐
                          │  router (bandit)      │     │ profile: store +  │
                          │  needs providers+cost │     │ importer (M3)     │
                          └──────────────────────┘     └─────────┬─────────┘
                                                                 │
                                                    battery(M4)──┤ passive(M6)
                                                                 ▼
                                                     ┌───────────────────────┐
                                                     │  ADAPTATION (M5)       │
                                                     │  reads deployment axis │
                                                     └───────────┬───────────┘
                                                                 ▼
                                                     ┌───────────────────────┐
                                                     │  GUI (M7) thin shell   │
                                                     │  + presentation profile│
                                                     └───────────────────────┘
```

**Critical path:** engine interfaces → providers + tools (parity) → profile store + importer →
adaptation → GUI. **Parallelisable off the engine:** providers, tools, router, and the storage/
crypto foundation can proceed concurrently once interfaces are frozen. Battery UI is needed for M4
*before* the full GUI shell (M7) — ship a **minimal battery-only window first**.

---

## 5. Phased roadmap (PRD §9 phases / §18 milestones)

| Milestone | Deliverable | Key deps |
|---|---|---|
| **M1** | Engine skeleton + Anthropic provider + core tools (fs/shell/git) end-to-end in CLI; fail-loud; event bus + ledger | — |
| **M2** | OpenRouter + Ollama/llama-server; test-runner tool; provider-neutral tool-call layer | M1 |
| **M3** | Storage (adiantum) + keychain + schema + **importer** (all templates incl. Digit Span/Sheehan) + two-axis scoring + provenance reweighting | M1 |
| **M4** | Quick-mode battery (4 tasks) in a minimal battery window; Go task-runner protocol; capacity-scoped scoring | M3 + battery UI |
| **M5** | Adaptation Engine v1 (verification, initiation+finishing, attention, impulsivity, workingmemory) + `spoon adapt` + `spoon stats` | M1, M3 |
| **M6** | Full battery + passive collectors → event bus → recalibration scaffolding | M4, M5 |
| **M7** | Wails GUI shell (3-runner CI) + profile-driven presentation + macOS a11y | M1, M5 |
| **M8** | Passive-driven recalibration loop + regret capture + adaptation-tension surfacing | M6 |
| Router | Personalised bandit — can land alongside M2 (needs providers+cost) | M1, providers |
| Eval | SWE-bench-style harness in CI — stand up by M2, grow thereafter | tools |
| Later | Concordance research track (opt-in) | post-v1 |

---

## 6. Key risks & open decisions for you

| # | Item | Recommendation / needs your call |
|---|---|---|
| R1 | **Wails a11y on Windows (WebView2 + NVDA) is fragile** — real risk given clinical/legal context | Keep Wails (timing works, battery needs it), but budget real cross-AT testing early; accept Windows a11y as a known risk or revisit Fyne for a11y-critical surfaces. **Your call.** |
| R2 | **GUI can't be a single static binary / can't single-machine cross-compile** | Accept: CLI = static per platform; GUI = native bundles + 3 CI runners. (No real alternative with any webview toolkit.) |
| R3 | **Verification adapter** is a *5th* adapter beyond PRD §6's four | Recommend adding it as first-class (highest-leverage check for task-monitoring support). Confirm. |
| R4 | **Retrieval approach** — lexical/agentic vs embeddings+HNSW | Recommend lexical first, optional pure-Go HNSW later. Confirm you're OK deferring vectors. |
| R5 | **SQLCipher file-format interop** — do you need it? | If no external-tool interop needed, adiantum (cgo-free) wins. Confirm no interop requirement. |
| R6 | Battery's ecological validity for executive constructs (it flatters engaged users) | Handled by provenance reweighting (§0.1); battery scoped to capacity. Monitor via `spoon stats`. |

---

## 7. Immediate next actions (M1 kickoff)

1. `go mod init`, scaffold the tree (§2), add Apache-2.0 headers + license CI gate.
2. Freeze the `Provider` / `Tool` / `Adapter` / `StepDirective` interfaces (unblocks parallel work).
3. Engine loop skeleton + fail-loud + in-process event bus + state-ledger blackboard.
4. Anthropic provider + fs/shell/git tools → first end-to-end CLI agent turn.
5. Stand up the storage foundation (adiantum + keychain + schema) in parallel.
```
