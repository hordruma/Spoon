// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/session"
)

// ErrHalted is returned when an adapter halts the loop or the user declines a
// confirmation gate. It is a clean stop, not a failure: the ledger is preserved
// and no work is silently retried.
var ErrHalted = errors.New("engine: loop halted")

// errTruncated marks a recovered max_tokens stop in the StepResult handed to
// adapters, so drift-sensitive ones (re-anchor) treat it as a failed step.
var errTruncated = errors.New("engine: response truncated at max_tokens")

// ConfirmFunc obtains a user decision at a confirmation gate. The CLI wires a
// terminal prompt; the GUI and tests supply their own. Returning (false, nil)
// means the user declined; a non-nil error is an infrastructure failure.
type ConfirmFunc func(ctx context.Context, req ConfirmRequest) (bool, error)

// Session is a single conversation: its transcript, the shared ledger blackboard,
// and the system prompt. The loop reads and appends History; adapters and
// collectors read/write Ledger.
type Session struct {
	System  string
	History []Message
	Ledger  *session.Ledger
}

// Engine runs the agent loop over one Provider, a Registry of tools/adapters, and
// the event bus. Construct with New; it is safe to reuse across sessions.
type Engine struct {
	provider  Provider
	registry  *Registry
	bus       *events.Bus
	confirm   ConfirmFunc
	model     string
	maxTokens int
	maxSteps  int

	// unknownToolCalls counts consecutive unknown-tool requests within a Run
	// (reset by any known tool call).
	unknownToolCalls int
	now              func() time.Time // injectable clock; defaults to time.Now
	sleep            func(time.Duration)
	onDelta          func(string)
}

// Options configures an Engine. Zero values fall back to sensible defaults.
type Options struct {
	Model     string
	MaxTokens int
	// MaxSteps caps how many provider round-trips a single Run may take before
	// failing loud. It is a runaway guard: without it, a model that keeps
	// re-issuing tool calls loops forever, burning tokens and money. Zero
	// selects defaultMaxSteps.
	MaxSteps int
	Confirm  ConfirmFunc
	Now      func() time.Time
	Sleep    func(time.Duration)
	// OnDelta, when set, switches provider calls to the streaming path and
	// receives each text delta as it arrives, so an interactive front end can
	// render the reply while it is being produced. The loop's semantics are
	// unchanged: it still acts on the fully reassembled Response.
	OnDelta func(delta string)
}

// defaultMaxSteps bounds a single Run's provider round-trips. Generous enough
// for real multi-tool tasks, low enough that a stuck loop stops in seconds-to-
// minutes rather than never.
const defaultMaxSteps = 100

// defaultMaxTokens is the output-budget floor. 4096 truncated real agentic
// turns; 16384 leaves room for tool-heavy responses without streaming.
const defaultMaxTokens = 16384

// maxPauseTurnContinues caps consecutive pause_turn re-sends so a provider that
// keeps pausing without progress cannot spin the loop forever.
const maxPauseTurnContinues = 3

// maxTruncationContinues caps how many consecutive max_tokens stops the loop
// will recover from by asking the model to continue. A model that keeps
// overrunning its budget is then failed loud rather than looped forever.
const maxTruncationContinues = 2

// maxUnknownToolCalls caps consecutive unknown-tool requests. The first few are
// answered with an error result naming the real tools (models routinely guess
// names like "read" or "glob" from other agents); past the cap the loop fails
// loud so a model that never recovers does not spin until max steps.
const maxUnknownToolCalls = 3

// contextExhaustedFraction: a max_tokens stop whose output used less than this
// fraction of the requested budget was not an output-budget overrun at all but
// a server-side context-window cap (Ollama's default num_ctx is 4096 and it
// reports the stop as "length"). Continuing would only truncate again, so it
// is reported as context exhaustion with the right remedy.
const contextExhaustedFraction = 0.25

// New builds an Engine. A nil Confirm defaults to auto-decline (safe: risky gates
// stop rather than silently proceed), which callers running non-interactively
// should override explicitly.
func New(p Provider, r *Registry, bus *events.Bus, opts Options) *Engine {
	e := &Engine{
		provider:  p,
		registry:  r,
		bus:       bus,
		confirm:   opts.Confirm,
		model:     opts.Model,
		maxTokens: opts.MaxTokens,
		maxSteps:  opts.MaxSteps,
		onDelta:   opts.OnDelta,
		now:       opts.Now,
		sleep:     opts.Sleep,
	}
	if e.maxSteps <= 0 {
		e.maxSteps = defaultMaxSteps
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.sleep == nil {
		e.sleep = time.Sleep
	}
	if e.maxTokens == 0 {
		e.maxTokens = defaultMaxTokens
	}
	if e.confirm == nil {
		e.confirm = func(context.Context, ConfirmRequest) (bool, error) { return false, nil }
	}
	return e
}

// Run drives the agent loop until the model ends its turn, an adapter halts, or a
// fail-loud error occurs. On any provider or tool error the loop returns the real
// error immediately (no retry, no fallback, no provider switch) with the ledger
// and transcript preserved for inspection.
func (e *Engine) Run(ctx context.Context, sess *Session) error {
	pauseTurns := 0
	truncations := 0
	idleNudged := false
	actedOnce := false
	e.unknownToolCalls = 0
	for step := 0; ; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if step >= e.maxSteps {
			e.emit("engine.maxsteps", e.provider.Name(), map[string]any{"max_steps": e.maxSteps})
			return fmt.Errorf("engine: exceeded max steps (%d) without the model ending its turn", e.maxSteps)
		}

		req := Request{
			System:    sess.System,
			Messages:  sess.History,
			Tools:     e.registry.ToolSpecs(),
			Model:     e.model,
			MaxTokens: e.maxTokens,
		}

		// Gate 1: before the provider call. Adapters inject guidance
		// (decomposition, drift re-anchor) or gate the whole step.
		sc := &StepContext{Ledger: sess.Ledger, Request: &req}
		gate, err := e.runBeforeStep(ctx, sc)
		if err != nil {
			return err
		}
		if stop, err := e.applyGate(ctx, sess, gate); stop {
			return err
		}
		if gate.inject != "" {
			// Persist the injected guidance into the transcript (not just this
			// one request) so the model sees a consistent history: on the next
			// turn its reply would otherwise answer a user message that does not
			// exist in sess.History.
			sess.History = append(sess.History, Message{Role: RoleUser, Text: gate.inject, Origin: "adapter"})
			req.Messages = sess.History
			for _, src := range gate.injectSources {
				e.emit("adapter.inject", src, map[string]any{"model": e.model})
			}
		}

		resp, err := e.generate(ctx, req)
		if err != nil {
			e.emit("provider.error", e.provider.Name(), map[string]any{
				"model": e.model, "error": err.Error(),
			})
			return fmt.Errorf("provider %s: %w", e.provider.Name(), err)
		}
		sess.History = append(sess.History, resp.Message)
		e.emit("provider.response", e.provider.Name(), map[string]any{
			"model": resp.Model, "stop": string(resp.StopReason),
			"in_tokens": resp.Usage.InputTokens, "out_tokens": resp.Usage.OutputTokens,
			"tool_calls": len(resp.Message.ToolCalls),
		})

		// A max-tokens stop means the response was truncated mid-thought (and any
		// tool call it emitted may be incomplete). Never execute those calls or
		// present the cut-off text as a completed turn: answer every tool_use
		// with an error result, tell the model it overran and ask it to continue
		// concisely, and re-send. Past maxTruncationContinues in a row, fail loud.
		if resp.StopReason == StopMaxTokens && resp.Usage.OutputTokens > 0 &&
			float64(resp.Usage.OutputTokens) < contextExhaustedFraction*float64(e.maxTokens) {
			e.emit("provider.context_exhausted", e.provider.Name(), map[string]any{
				"model": resp.Model, "in_tokens": resp.Usage.InputTokens, "out_tokens": resp.Usage.OutputTokens, "max_tokens": e.maxTokens,
			})
			return fmt.Errorf("provider %s: response stopped after %d output tokens with %d in context, far below the %d-token budget: the server's context window is exhausted, not the output budget (for Ollama, raise num_ctx via OLLAMA_CONTEXT_LENGTH or a Modelfile); or shorten the task",
				e.provider.Name(), resp.Usage.OutputTokens, resp.Usage.InputTokens, e.maxTokens)
		}
		if resp.StopReason == StopMaxTokens {
			truncations++
			e.emit("provider.truncated", e.provider.Name(), map[string]any{
				"model": resp.Model, "max_tokens": e.maxTokens, "consecutive": truncations,
			})
			if truncations > maxTruncationContinues {
				return fmt.Errorf("provider %s: response truncated at max_tokens (%d) %d times in a row; raise --max-tokens or shorten the task", e.provider.Name(), e.maxTokens, truncations)
			}
			if n := len(resp.Message.ToolCalls); n > 0 {
				actedOnce = true // it tried to act; the idle nudge is for models that never do
				results := make([]ToolResult, 0, n)
				for _, call := range resp.Message.ToolCalls {
					results = append(results, ToolResult{
						CallID:  call.ID,
						Content: "not executed: the response was truncated at the output limit, so this call may be incomplete",
						IsError: true,
					})
				}
				sess.History = append(sess.History, Message{Role: RoleTool, ToolResults: results})
			}
			sess.History = append(sess.History, Message{Role: RoleUser, Origin: "engine", Text: fmt.Sprintf(
				"Your previous response was cut off at the output limit (%d tokens). Continue from where you stopped, more concisely; re-issue any tool call that was cut off.", e.maxTokens)})
			e.afterStep(ctx, &StepResult{Ledger: sess.Ledger, Response: resp, Err: errTruncated})
			sess.Ledger.AdvanceStep()
			continue
		}
		truncations = 0

		// Refusal and context-window exhaustion would otherwise present an empty
		// response as a clean completion. Fail loud with the raw stop reason.
		if resp.StopReason == StopRefusal {
			return fmt.Errorf("provider %s: model refused the request (stop reason %q)", e.provider.Name(), resp.RawStopReason)
		}
		if resp.StopReason == StopContextExceeded {
			return fmt.Errorf("provider %s: model context window exceeded (stop reason %q); compact or shorten the session", e.provider.Name(), resp.RawStopReason)
		}

		// pause_turn is continue-able: the provider paused a long turn and
		// expects the transcript re-sent as-is. Cap consecutive continuations.
		if resp.StopReason == StopPauseTurn && len(resp.Message.ToolCalls) == 0 {
			pauseTurns++
			if pauseTurns > maxPauseTurnContinues {
				return fmt.Errorf("provider %s: %d consecutive pause_turn stops without progress", e.provider.Name(), pauseTurns)
			}
			e.emit("provider.pause_turn", e.provider.Name(), map[string]any{
				"model": resp.Model, "consecutive": pauseTurns,
			})
			continue
		}
		pauseTurns = 0

		// No tool calls => the model finished its turn. One exception: a model
		// that has not yet taken a single action (small models routinely
		// answer an adapter's "name your first step" by naming it and stopping)
		// gets one nudge to act before the turn is accepted as complete.
		if len(resp.Message.ToolCalls) == 0 {
			if !actedOnce && !idleNudged && len(req.Tools) > 0 {
				idleNudged = true
				e.emit("engine.idle_nudge", e.provider.Name(), map[string]any{"model": resp.Model})
				sess.History = append(sess.History, Message{Role: RoleUser, Origin: "engine", Text: "You have not taken any action yet. Do the step you described now by calling a tool; only end your turn once the task is actually done or genuinely impossible."})
				sess.Ledger.AdvanceStep()
				continue
			}
			e.afterStep(ctx, &StepResult{Ledger: sess.Ledger, Response: resp})
			return nil
		}
		// Only a real action counts: a turn consisting solely of unknown-tool
		// guesses leaves the model as idle as before, so the nudge stays armed.

		// Execute each requested tool, gating on per-call risk. On the first
		// failure we still answer every tool_use block — an error result for the
		// failing call and a "not executed" result for any calls after it — so
		// the transcript never ends on an unanswered tool_use (which a provider
		// rejects with a 400 on the next request, breaking resumption).
		results := make([]ToolResult, 0, len(resp.Message.ToolCalls))
		var runErr error
		for i := range resp.Message.ToolCalls {
			call := resp.Message.ToolCalls[i]
			res, err := e.execTool(ctx, sess, &req, call)
			if err != nil {
				runErr = err
				results = append(results, ToolResult{CallID: call.ID, Content: err.Error(), IsError: true})
				for j := i + 1; j < len(resp.Message.ToolCalls); j++ {
					results = append(results, ToolResult{
						CallID:  resp.Message.ToolCalls[j].ID,
						Content: "not executed: a prior tool call in this turn failed",
						IsError: true,
					})
				}
				break
			}
			results = append(results, res)
		}
		sess.History = append(sess.History, Message{Role: RoleTool, ToolResults: results})
		if e.unknownToolCalls == 0 {
			actedOnce = true
		}
		if runErr != nil {
			// Adapters must observe the failure (e.g. the re-anchor drift trigger
			// keys off failed steps) before the loop fails loud.
			e.afterStep(ctx, &StepResult{Ledger: sess.Ledger, Err: runErr})
			return runErr // fail-loud: infrastructure/tool failure or declined gate
		}
		sess.Ledger.AdvanceStep()
	}
}

// execTool classifies a single tool call's risk, runs Gate 2 (per-call adapter
// interception), executes the tool, and reports the outcome to AfterStep.
func (e *Engine) execTool(ctx context.Context, sess *Session, req *Request, call ToolCall) (ToolResult, error) {
	// Resolve rather than plain lookup: a deferred tool called directly by
	// name activates on first use, so resolution never blocks a model that
	// already knows what it needs. A truly unknown name is a model error, not
	// an infrastructure failure: answer it with an error result that lists the
	// real tools so the model can recover, and only fail loud once it has
	// guessed wrong maxUnknownToolCalls times in a row.
	tool, activated, ok := e.registry.Resolve(call.Name)
	if !ok {
		e.unknownToolCalls++
		e.emit("tool.unknown", "engine", map[string]any{"tool": call.Name, "consecutive": e.unknownToolCalls})
		if e.unknownToolCalls > maxUnknownToolCalls {
			return ToolResult{}, fmt.Errorf("engine: model requested unknown tool %q (%d unknown tool calls in a row)", call.Name, e.unknownToolCalls)
		}
		names := make([]string, 0, len(e.registry.ToolSpecs()))
		for _, spec := range e.registry.ToolSpecs() {
			names = append(names, spec.Name)
		}
		res := ToolResult{
			CallID:  call.ID,
			Content: fmt.Sprintf("unknown tool %q. Available tools: %s. Use one of these exactly as named.", call.Name, strings.Join(names, ", ")),
			IsError: true,
		}
		e.afterStep(ctx, &StepResult{Ledger: sess.Ledger, ToolCall: &call, ToolResult: &res})
		return res, nil
	}
	e.unknownToolCalls = 0
	if activated {
		e.emit("tool.resolved", "engine", map[string]any{"tool": call.Name})
	}
	risk := tool.Classify(call.Input)

	sc := &StepContext{
		Ledger:          sess.Ledger,
		Request:         req,
		PendingToolCall: &call,
		PendingRisk:     risk,
	}
	gate, err := e.runBeforeStep(ctx, sc)
	if err != nil {
		return ToolResult{}, err
	}
	if gate.cooldown > 0 {
		e.emit("adapter.cooldown", gate.cooldownSource, map[string]any{
			"tool": call.Name, "risk": risk.String(), "ms": gate.cooldown.Milliseconds(),
		})
		e.sleep(gate.cooldown)
	}
	if gate.confirm != nil {
		ok, err := e.confirm(ctx, *gate.confirm)
		if err != nil {
			return ToolResult{}, fmt.Errorf("confirmation gate: %w", err)
		}
		if !ok {
			e.emit("adapter.declined", gate.confirmSource, map[string]any{
				"tool": call.Name, "risk": risk.String(),
			})
			return ToolResult{}, fmt.Errorf("%w: user declined %s (%s)", ErrHalted, call.Name, risk)
		}
		// Approved: the gate's friction was proceeded through. Emitting this lets
		// telemetry pair a preceding impulsivity cooldown with the eventual
		// decision (a cooldown then an approval is an override; then a decline is
		// the pause doing its job).
		e.emit("gate.approved", gate.confirmSource, map[string]any{
			"tool": call.Name, "risk": risk.String(), "cooldown_ms": gate.cooldown.Milliseconds(),
		})
	}
	if gate.halt {
		return ToolResult{}, fmt.Errorf("%w: adapter %s halted before %s", ErrHalted, gate.haltSource, call.Name)
	}
	if gate.inject != "" {
		// Persist Gate-2 injections into the transcript exactly like Gate-1's:
		// the model must see the guidance as history, not a phantom edit. The
		// provider layer merges this with the following tool-result message so
		// wire role alternation holds.
		sess.History = append(sess.History, Message{Role: RoleUser, Text: gate.inject, Origin: "adapter"})
		req.Messages = sess.History
		for _, src := range gate.injectSources {
			e.emit("adapter.inject", src, map[string]any{"model": e.model})
		}
	}

	e.emit("tool.exec", call.Name, map[string]any{"risk": risk.String()})
	res, err := tool.Execute(ctx, call.Input)
	if err != nil {
		e.emit("tool.error", call.Name, map[string]any{"error": err.Error()})
		return ToolResult{}, fmt.Errorf("tool %s: %w", call.Name, err)
	}
	res.CallID = call.ID
	e.emit("tool.result", call.Name, map[string]any{
		"is_error": res.IsError, "preview": preview(res.Content, 400), "bytes": len(res.Content),
	})
	e.afterStep(ctx, &StepResult{
		Ledger: sess.Ledger, Response: nil,
		ToolCall: &call, ToolResult: &res,
	})
	return res, nil
}

// mergedGate is the loop-level reduction of every adapter's BeforeStep directive
// for one gate point: the strongest gating action plus accumulated injections.
type mergedGate struct {
	halt           bool
	haltSource     string
	confirm        *ConfirmRequest
	confirmSource  string
	cooldown       time.Duration
	cooldownSource string
	inject         string
	injectSources  []string
}

// runBeforeStep runs every adapter's BeforeStep in priority order and merges the
// directives. A Confirm or Halt short-circuits the chain (an earlier, higher-
// priority adapter's gate wins immediately), matching §3.1's short-circuit rule.
func (e *Engine) runBeforeStep(ctx context.Context, sc *StepContext) (mergedGate, error) {
	var g mergedGate
	for _, a := range e.registry.Adapters() {
		d, err := a.BeforeStep(ctx, sc)
		if err != nil {
			return g, fmt.Errorf("adapter %s: %w", a.Name(), err)
		}
		if d == nil {
			continue
		}
		switch d.Kind {
		case DirectiveProceed:
			// nothing
		case DirectiveInject:
			if d.Inject != "" {
				if g.inject != "" {
					g.inject += "\n\n"
				}
				g.inject += d.Inject
				g.injectSources = append(g.injectSources, a.Name())
			}
		case DirectiveCooldown:
			if d.Cooldown > g.cooldown {
				g.cooldown, g.cooldownSource = d.Cooldown, a.Name()
			}
		case DirectiveConfirm:
			g.confirm, g.confirmSource = d.Confirm, a.Name()
			return g, nil // short-circuit: surface this gate now
		case DirectiveHalt:
			g.halt, g.haltSource = true, a.Name()
			return g, nil // short-circuit
		}
	}
	return g, nil
}

// applyGate handles a Gate-1 (pre-provider) merged directive. It returns
// stop=true when the loop should end, with the appropriate error (nil for a
// clean user-declined stop is intentionally still ErrHalted so callers can tell
// a stop from a completed turn).
func (e *Engine) applyGate(ctx context.Context, sess *Session, g mergedGate) (stop bool, err error) {
	if g.cooldown > 0 {
		e.emit("adapter.cooldown", g.cooldownSource, map[string]any{
			"ms": g.cooldown.Milliseconds(),
		})
		e.sleep(g.cooldown)
	}
	if g.confirm != nil {
		ok, cerr := e.confirm(ctx, *g.confirm)
		if cerr != nil {
			return true, fmt.Errorf("confirmation gate: %w", cerr)
		}
		if !ok {
			return true, fmt.Errorf("%w: user declined at %s", ErrHalted, g.confirmSource)
		}
	}
	if g.halt {
		return true, fmt.Errorf("%w: adapter %s", ErrHalted, g.haltSource)
	}
	return false, nil
}

// afterStep runs every adapter's AfterStep, in priority order, swallowing adapter
// errors into events (AfterStep is bookkeeping; it must not fail the completed
// step). The loop's fail-loud contract governs the step itself, not telemetry.
func (e *Engine) afterStep(ctx context.Context, sr *StepResult) {
	for _, a := range e.registry.Adapters() {
		if err := a.AfterStep(ctx, sr); err != nil {
			e.emit("adapter.aftererror", a.Name(), map[string]any{"error": err.Error()})
		}
	}
}

// emit publishes an event if a bus is configured.
func (e *Engine) emit(typ, source string, data map[string]any) {
	if e.bus == nil {
		return
	}
	e.bus.Publish(events.Event{Type: typ, Source: source, Time: e.now(), Data: data})
}

// generate performs one provider round-trip, streaming when a delta consumer
// is attached and falling back to the plain call otherwise. A stream that ends
// without a Done chunk is a provider contract violation and fails loud.
func (e *Engine) generate(ctx context.Context, req Request) (*Response, error) {
	if e.onDelta == nil {
		return e.provider.Generate(ctx, req)
	}
	ch, err := e.provider.Stream(ctx, req)
	if err != nil {
		return nil, err
	}
	for chunk := range ch {
		if chunk.TextDelta != "" {
			e.onDelta(chunk.TextDelta)
		}
		if chunk.Done {
			if chunk.Response == nil {
				return nil, fmt.Errorf("stream finished without a response")
			}
			return chunk.Response, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("stream closed before completion")
}

// preview bounds tool output for event consumers (a UI card, telemetry) so a
// large file read never rides along on the bus in full.
func preview(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "…"
}
