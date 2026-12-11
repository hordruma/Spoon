// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/session"
)

// scriptedProvider returns pre-canned responses in order, so the loop can be
// exercised without a real model. It doubles as the reference for how a real
// Provider hands normalised tool calls back to the loop.
type scriptedProvider struct {
	responses []*Response
	i         int
	err       error
}

func (p *scriptedProvider) Name() string { return "scripted" }

func (p *scriptedProvider) Generate(_ context.Context, _ Request) (*Response, error) {
	if p.err != nil {
		return nil, p.err
	}
	if p.i >= len(p.responses) {
		return nil, errors.New("scriptedProvider: ran out of responses")
	}
	r := p.responses[p.i]
	p.i++
	return r, nil
}

func (p *scriptedProvider) Stream(context.Context, Request) (<-chan StreamChunk, error) {
	return nil, errors.New("not implemented")
}

// echoTool records the last input it saw and echoes it back. Classify reports a
// caller-set risk so tests can drive the risk gate.
type echoTool struct {
	risk     RiskLevel
	lastSeen json.RawMessage
	execErr  error
	calls    int
}

func (t *echoTool) Name() string                       { return "echo" }
func (t *echoTool) Description() string                { return "echoes its input" }
func (t *echoTool) Schema() json.RawMessage            { return json.RawMessage(`{"type":"object"}`) }
func (t *echoTool) Classify(json.RawMessage) RiskLevel { return t.risk }

func (t *echoTool) Execute(_ context.Context, in json.RawMessage) (ToolResult, error) {
	t.calls++
	if t.execErr != nil {
		return ToolResult{}, t.execErr
	}
	t.lastSeen = in
	return ToolResult{Content: string(in)}, nil
}

func newSession() *Session {
	return &Session{
		System:  "test",
		History: []Message{{Role: RoleUser, Text: "go"}},
		Ledger:  session.New("t1", time.Unix(0, 0)),
	}
}

func fixedClock() func() time.Time { return func() time.Time { return time.Unix(0, 0) } }

// A full turn: model requests a tool, loop executes it, feeds the result back,
// model ends its turn.
func TestRun_ToolCallThenEndTurn(t *testing.T) {
	tool := &echoTool{risk: RiskLow}
	reg := NewRegistry()
	if err := reg.RegisterTool(tool); err != nil {
		t.Fatal(err)
	}
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{"x":1}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, events.New(8), Options{Now: fixedClock(), Sleep: func(time.Duration) {}})

	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(tool.lastSeen) != `{"x":1}` {
		t.Fatalf("tool did not receive input, got %q", tool.lastSeen)
	}
	// user, assistant(toolcall), tool(result), assistant(done)
	if len(sess.History) != 4 {
		t.Fatalf("want 4 history messages, got %d", len(sess.History))
	}
	if got := sess.History[2].ToolResults[0].CallID; got != "c1" {
		t.Fatalf("tool result CallID not correlated, got %q", got)
	}
}

// Fail-loud: a provider error surfaces immediately, unwrapped, with no retry.
func TestRun_ProviderErrorFailsLoud(t *testing.T) {
	wantErr := errors.New("boom")
	prov := &scriptedProvider{err: wantErr}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if !errors.Is(err, wantErr) {
		t.Fatalf("want wrapped %v, got %v", wantErr, err)
	}
}

// An unknown tool named by the model is answered with an error result that
// names the real tools, so the model can recover and finish the turn.
func TestRun_UnknownToolReportedToModel(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "glob", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c2", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := sess.History[2].ToolResults[0]
	if !res.IsError || res.CallID != "c1" || !strings.Contains(res.Content, `unknown tool "glob"`) || !strings.Contains(res.Content, "echo") {
		t.Fatalf("want error result naming the unknown tool and the available ones, got %+v", res)
	}
}

// Repeated unknown-tool guesses are bounded: past the cap the loop fails loud.
func TestRun_UnknownToolRepeatedFailsLoud(t *testing.T) {
	var responses []*Response
	for i := 0; i <= maxUnknownToolCalls; i++ {
		responses = append(responses, &Response{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: fmt.Sprintf("c%d", i), Name: "nope", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse})
	}
	prov := &scriptedProvider{responses: responses}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("want unknown-tool error after %d guesses, got %v", maxUnknownToolCalls+1, err)
	}
	if prov.i != maxUnknownToolCalls+1 {
		t.Fatalf("want %d provider calls, got %d", maxUnknownToolCalls+1, prov.i)
	}
}

// A destructive tool call is gated: a declining ConfirmFunc halts the loop.
func TestRun_ConfirmGateDeclineHalts(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskDestructive})
	reg.RegisterAdapter(&gatingAdapter{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
	}}
	declined := ConfirmFunc(func(context.Context, ConfirmRequest) (bool, error) { return false, nil })
	e := New(prov, reg, nil, Options{Confirm: declined, Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if !errors.Is(err, ErrHalted) {
		t.Fatalf("want ErrHalted, got %v", err)
	}
}

// A max-tokens stop is recovered: any cut-off tool call is answered with an
// error result (never executed), the model is asked to continue, and the turn
// completes on the follow-up response.
func TestRun_TruncatedResponseContinues(t *testing.T) {
	reg := NewRegistry()
	echo := &echoTool{}
	_ = reg.RegisterTool(echo)
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "half an answ", ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopMaxTokens},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if echo.calls != 0 {
		t.Fatalf("a truncated tool call must not execute, ran %d times", echo.calls)
	}
	// history: user, assistant(truncated), tool(error), user(continue), assistant(done)
	if len(sess.History) != 5 {
		t.Fatalf("want 5 history messages, got %d", len(sess.History))
	}
	if r := sess.History[2].ToolResults[0]; !r.IsError || r.CallID != "c1" {
		t.Fatalf("want error result for the cut-off call, got %+v", r)
	}
	if m := sess.History[3]; m.Role != RoleUser || !strings.Contains(m.Text, "cut off") {
		t.Fatalf("want continue prompt, got %+v", m)
	}
}

// Persistent truncation is bounded: past maxTruncationContinues in a row the
// loop fails loud rather than looping forever.
func TestRun_TruncatedRepeatedlyFailsLoud(t *testing.T) {
	var responses []*Response
	for i := 0; i <= maxTruncationContinues; i++ {
		responses = append(responses, &Response{Message: Message{Role: RoleAssistant, Text: "half"}, StopReason: StopMaxTokens})
	}
	prov := &scriptedProvider{responses: responses}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("want truncation error, got %v", err)
	}
}

// A refusal stop with no tool calls is a fail-loud error, never an empty success.
func TestRun_RefusalFailsLoud(t *testing.T) {
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant}, StopReason: StopRefusal, RawStopReason: "refusal"},
	}}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil {
		t.Fatal("want refusal error, got nil")
	}
}

// Context-window exhaustion is a fail-loud error, never an empty success.
func TestRun_ContextExceededFailsLoud(t *testing.T) {
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant}, StopReason: StopContextExceeded, RawStopReason: "model_context_window_exceeded"},
	}}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil {
		t.Fatal("want context-exceeded error, got nil")
	}
}

// pause_turn with no tool calls is continue-able: the loop re-sends and the turn
// completes on the follow-up response.
func TestRun_PauseTurnContinues(t *testing.T) {
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "working"}, StopReason: StopPauseTurn, RawStopReason: "pause_turn"},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.i != 2 {
		t.Fatalf("want 2 provider calls (pause then resume), got %d", prov.i)
	}
	if got := sess.History[len(sess.History)-1].Text; got != "done" {
		t.Fatalf("want final turn %q, got %q", "done", got)
	}
}

// Consecutive pause_turn stops are capped: after maxPauseTurnContinues
// continuations the loop fails loud instead of spinning.
func TestRun_PauseTurnCapFailsLoud(t *testing.T) {
	pause := &Response{Message: Message{Role: RoleAssistant}, StopReason: StopPauseTurn, RawStopReason: "pause_turn"}
	prov := &scriptedProvider{responses: []*Response{pause, pause, pause, pause, pause}}
	e := New(prov, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil {
		t.Fatal("want pause_turn cap error, got nil")
	}
	if prov.i != maxPauseTurnContinues+1 {
		t.Fatalf("want %d provider calls before the cap trips, got %d", maxPauseTurnContinues+1, prov.i)
	}
}

// loopingProvider always asks for the same tool, so the loop can only end via
// the max-steps runaway guard.
type loopingProvider struct{ calls int }

func (p *loopingProvider) Name() string { return "looping" }
func (p *loopingProvider) Generate(context.Context, Request) (*Response, error) {
	p.calls++
	return &Response{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
		{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
	}}, StopReason: StopToolUse}, nil
}
func (p *loopingProvider) Stream(context.Context, Request) (<-chan StreamChunk, error) {
	return nil, errors.New("not implemented")
}

// A model that never ends its turn is stopped by the max-steps guard.
func TestRun_MaxStepsGuard(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskLow})
	prov := &loopingProvider{}
	e := New(prov, reg, nil, Options{MaxSteps: 5, Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil {
		t.Fatal("want max-steps error, got nil")
	}
	if prov.calls != 5 {
		t.Fatalf("want exactly 5 provider calls, got %d", prov.calls)
	}
}

// A declined gate must still leave every tool_use answered so the transcript is
// resumable (no dangling tool_use → no provider 400 on the next request).
func TestRun_DeclinedGateAnswersToolUse(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskDestructive})
	reg.RegisterAdapter(&gatingAdapter{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
			{ID: "c2", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
	}}
	declined := ConfirmFunc(func(context.Context, ConfirmRequest) (bool, error) { return false, nil })
	e := New(prov, reg, nil, Options{Confirm: declined, Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); !errors.Is(err, ErrHalted) {
		t.Fatalf("want ErrHalted, got %v", err)
	}
	final := sess.History[len(sess.History)-1]
	if final.Role != RoleTool {
		t.Fatalf("history must end on a tool message, got role %q", final.Role)
	}
	if len(final.ToolResults) != 2 {
		t.Fatalf("want both tool_use blocks answered, got %d results", len(final.ToolResults))
	}
	ids := map[string]bool{final.ToolResults[0].CallID: true, final.ToolResults[1].CallID: true}
	if !ids["c1"] || !ids["c2"] {
		t.Fatalf("tool results must correlate to c1 and c2, got %+v", final.ToolResults)
	}
}

// A cooldown adapter that runs BEFORE a confirm gate (lower priority) must have
// its cooldown applied even though the gate's Confirm short-circuits the chain —
// this is the interaction that the impulsivity priority fix relies on.
func TestRun_CooldownAppliesBeforeConfirmShortCircuit(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskDestructive})
	reg.RegisterAdapter(&cooldownAdapter{}) // priority -1100, runs first
	reg.RegisterAdapter(&gatingAdapter{})   // priority 0, confirms + short-circuits
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
	}}
	var slept time.Duration
	approved := ConfirmFunc(func(context.Context, ConfirmRequest) (bool, error) { return true, nil })
	e := New(prov, reg, nil, Options{Confirm: approved, Sleep: func(d time.Duration) { slept += d }})
	// The scripted provider runs out after the tool result, so Run ends with the
	// "ran out of responses" error — we only care that the cooldown fired.
	_ = e.Run(context.Background(), newSession())
	if slept == 0 {
		t.Fatal("cooldown did not fire before the confirm gate")
	}
}

// A Gate-2 injection (BeforeStep with a pending tool call) must persist into
// the session history and emit adapter.inject, matching Gate-1 behavior.
func TestRun_Gate2InjectPersistsToHistory(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskLow})
	reg.RegisterAdapter(&gate2InjectAdapter{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	bus := events.New(16)
	ch, unsub := bus.Subscribe()
	defer unsub()
	e := New(prov, reg, bus, Options{Now: fixedClock(), Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// user, assistant(toolcall), user(inject), tool(result), assistant(done)
	if len(sess.History) != 5 {
		t.Fatalf("want 5 history messages, got %d: %+v", len(sess.History), sess.History)
	}
	if got := sess.History[2]; got.Role != RoleUser || got.Text != "check the ledger" {
		t.Fatalf("injection not persisted before tool results, got %+v", got)
	}
	found := false
	for done := false; !done; {
		select {
		case ev := <-ch:
			if ev.Type == "adapter.inject" && ev.Source == "gate2inject" {
				found = true
			}
		default:
			done = true
		}
	}
	if !found {
		t.Fatal("adapter.inject event not emitted for Gate-2 injection")
	}
}

// gate2InjectAdapter injects guidance only when a tool call is pending (Gate 2).
type gate2InjectAdapter struct{}

func (gate2InjectAdapter) Name() string  { return "gate2inject" }
func (gate2InjectAdapter) Priority() int { return 0 }
func (gate2InjectAdapter) BeforeStep(_ context.Context, sc *StepContext) (*StepDirective, error) {
	if sc.PendingToolCall != nil {
		return &StepDirective{Kind: DirectiveInject, Source: "gate2inject", Inject: "check the ledger"}, nil
	}
	return nil, nil
}
func (gate2InjectAdapter) AfterStep(context.Context, *StepResult) error { return nil }

// A Gate-1 cooldown must emit adapter.cooldown before sleeping, mirroring the
// Gate-2 path in execTool.
func TestRun_Gate1CooldownEmitsEvent(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterAdapter(&gate1CooldownAdapter{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	bus := events.New(16)
	ch, unsub := bus.Subscribe()
	defer unsub()
	var slept time.Duration
	e := New(prov, reg, bus, Options{Now: fixedClock(), Sleep: func(d time.Duration) { slept += d }})
	if err := e.Run(context.Background(), newSession()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if slept == 0 {
		t.Fatal("gate-1 cooldown did not sleep")
	}
	found := false
	for done := false; !done; {
		select {
		case ev := <-ch:
			if ev.Type == "adapter.cooldown" && ev.Source == "gate1cooldown" {
				found = true
			}
		default:
			done = true
		}
	}
	if !found {
		t.Fatal("adapter.cooldown event not emitted at Gate 1")
	}
}

// gate1CooldownAdapter imposes a cooldown only at Gate 1 (no pending tool call).
type gate1CooldownAdapter struct{}

func (gate1CooldownAdapter) Name() string  { return "gate1cooldown" }
func (gate1CooldownAdapter) Priority() int { return 0 }
func (gate1CooldownAdapter) BeforeStep(_ context.Context, sc *StepContext) (*StepDirective, error) {
	if sc.PendingToolCall == nil {
		return &StepDirective{Kind: DirectiveCooldown, Source: "gate1cooldown", Cooldown: 10 * time.Millisecond}, nil
	}
	return nil, nil
}
func (gate1CooldownAdapter) AfterStep(context.Context, *StepResult) error { return nil }

// A tool-execution failure must reach AfterStep as a StepResult carrying Err so
// adapters (e.g. the re-anchor drift trigger) observe failures.
func TestRun_ToolErrorReachesAfterStep(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{risk: RiskLow, execErr: errors.New("disk on fire")})
	rec := &recordingAdapter{}
	reg.RegisterAdapter(rec)
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	if err := e.Run(context.Background(), newSession()); err == nil {
		t.Fatal("want tool error, got nil")
	}
	var sawErr bool
	for _, sr := range rec.results {
		if sr.Err != nil {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("AfterStep never observed a StepResult with Err set")
	}
}

// recordingAdapter captures every StepResult handed to AfterStep.
type recordingAdapter struct{ results []*StepResult }

func (r *recordingAdapter) Name() string  { return "recorder" }
func (r *recordingAdapter) Priority() int { return 100 }
func (r *recordingAdapter) BeforeStep(context.Context, *StepContext) (*StepDirective, error) {
	return nil, nil
}
func (r *recordingAdapter) AfterStep(_ context.Context, sr *StepResult) error {
	r.results = append(r.results, sr)
	return nil
}

// The engine's output-budget floor is 16384, not the old 4096.
func TestNew_DefaultMaxTokens(t *testing.T) {
	e := New(&scriptedProvider{}, NewRegistry(), nil, Options{})
	if e.maxTokens != 16384 {
		t.Fatalf("default maxTokens = %d, want 16384", e.maxTokens)
	}
}

// cooldownAdapter imposes a cooldown before any destructive call. Priority is
// below the gating adapter so it runs first (mirrors impulsivity vs risk gate).
type cooldownAdapter struct{}

func (cooldownAdapter) Name() string  { return "cooldown" }
func (cooldownAdapter) Priority() int { return -1100 }
func (cooldownAdapter) BeforeStep(_ context.Context, sc *StepContext) (*StepDirective, error) {
	if sc.PendingToolCall != nil && sc.PendingRisk == RiskDestructive {
		return &StepDirective{Kind: DirectiveCooldown, Source: "cooldown", Cooldown: 50 * time.Millisecond}, nil
	}
	return nil, nil
}
func (cooldownAdapter) AfterStep(context.Context, *StepResult) error { return nil }

// gatingAdapter demands confirmation for any destructive pending tool call.
type gatingAdapter struct{}

func (gatingAdapter) Name() string  { return "gate" }
func (gatingAdapter) Priority() int { return 0 }

func (gatingAdapter) BeforeStep(_ context.Context, sc *StepContext) (*StepDirective, error) {
	if sc.PendingToolCall != nil && sc.PendingRisk == RiskDestructive {
		return &StepDirective{
			Kind:    DirectiveConfirm,
			Source:  "gate",
			Confirm: &ConfirmRequest{Action: sc.PendingToolCall.Name, Risk: sc.PendingRisk},
		}, nil
	}
	return nil, nil
}

func (gatingAdapter) AfterStep(context.Context, *StepResult) error { return nil }

// A "length" stop that used only a sliver of the output budget is server-side
// context exhaustion (Ollama's num_ctx), reported as such rather than retried.
func TestRun_ContextExhaustedViaLengthStop(t *testing.T) {
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant}, StopReason: StopMaxTokens,
			Usage: Usage{InputTokens: 4080, OutputTokens: 16}},
	}}
	e := New(prov, NewRegistry(), nil, Options{MaxTokens: 16384, Sleep: func(time.Duration) {}})
	err := e.Run(context.Background(), newSession())
	if err == nil || !strings.Contains(err.Error(), "context window is exhausted") {
		t.Fatalf("want context-exhausted error, got %v", err)
	}
	if prov.i != 1 {
		t.Fatalf("want no retry, got %d provider calls", prov.i)
	}
}

// A model that ends its first turn without any tool call is nudged once to act;
// the turn then completes normally once it has acted.
func TestRun_IdleFirstTurnNudgedOnce(t *testing.T) {
	reg := NewRegistry()
	echo := &echoTool{}
	_ = reg.RegisterTool(echo)
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "First step: read the file."}, StopReason: StopEndTurn},
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if echo.calls != 1 || prov.i != 3 {
		t.Fatalf("want nudge then action then completion, got calls=%d provider=%d", echo.calls, prov.i)
	}
	if m := sess.History[2]; m.Role != RoleUser || !strings.Contains(m.Text, "not taken any action") {
		t.Fatalf("want nudge message, got %+v", m)
	}
}

// The nudge is bounded: a model that still declines to act after one nudge is
// allowed to end its turn (no infinite loop), and a tool-less registry never
// nudges at all.
func TestRun_IdleNudgeBounded(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterTool(&echoTool{})
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "no"}, StopReason: StopEndTurn},
		{Message: Message{Role: RoleAssistant, Text: "still no"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	if err := e.Run(context.Background(), newSession()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.i != 2 {
		t.Fatalf("want exactly one nudge, got %d provider calls", prov.i)
	}
	bare := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "answer"}, StopReason: StopEndTurn},
	}}
	e = New(bare, NewRegistry(), nil, Options{Sleep: func(time.Duration) {}})
	if err := e.Run(context.Background(), newSession()); err != nil || bare.i != 1 {
		t.Fatalf("tool-less registry must not nudge: err=%v calls=%d", err, bare.i)
	}
}

// A turn made only of unknown-tool guesses does not count as acting: a model
// that then gives up with text is still nudged once.
func TestRun_UnknownToolThenIdleStillNudged(t *testing.T) {
	reg := NewRegistry()
	echo := &echoTool{}
	_ = reg.RegisterTool(echo)
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "read", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "I'll read the file."}, StopReason: StopEndTurn},
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c2", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}})
	if err := e.Run(context.Background(), newSession()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if echo.calls != 1 || prov.i != 4 {
		t.Fatalf("want nudge after the idle text, got calls=%d provider=%d", echo.calls, prov.i)
	}
}

// streamingProvider serves canned responses over the Stream path, splitting
// the text into deltas, so the loop's streaming branch can be exercised.
type streamingProvider struct {
	responses []*Response
	i         int
	generated int
}

func (p *streamingProvider) Name() string { return "streaming" }
func (p *streamingProvider) Generate(context.Context, Request) (*Response, error) {
	p.generated++
	return nil, errors.New("Generate must not be used when OnDelta is set")
}
func (p *streamingProvider) Stream(_ context.Context, _ Request) (<-chan StreamChunk, error) {
	if p.i >= len(p.responses) {
		return nil, errors.New("streamingProvider: ran out of responses")
	}
	resp := p.responses[p.i]
	p.i++
	ch := make(chan StreamChunk, len(resp.Message.Text)+1)
	for _, r := range resp.Message.Text {
		ch <- StreamChunk{TextDelta: string(r)}
	}
	ch <- StreamChunk{Done: true, Response: resp}
	close(ch)
	return ch, nil
}

// With OnDelta set the loop streams: deltas arrive in order and the turn still
// completes on the reassembled response, tool calls included.
func TestRun_StreamsDeltasWhenOnDeltaSet(t *testing.T) {
	reg := NewRegistry()
	echo := &echoTool{}
	_ = reg.RegisterTool(echo)
	prov := &streamingProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, Text: "look", ToolCalls: []ToolCall{
			{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	var got strings.Builder
	e := New(prov, reg, nil, Options{Sleep: func(time.Duration) {}, OnDelta: func(d string) { got.WriteString(d) }})
	if err := e.Run(context.Background(), newSession()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.String() != "lookdone" {
		t.Fatalf("deltas = %q, want %q", got.String(), "lookdone")
	}
	if echo.calls != 1 || prov.generated != 0 {
		t.Fatalf("want tool executed once via the stream path, got calls=%d generate=%d", echo.calls, prov.generated)
	}
}
