// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hordruma/spoon/internal/engine"
)

// scripted serves canned responses over Stream (the path OnDelta selects).
type scripted struct {
	responses []*engine.Response
	i         int
}

func (p *scripted) Name() string { return "scripted" }
func (p *scripted) Generate(context.Context, engine.Request) (*engine.Response, error) {
	return nil, errors.New("streaming expected")
}
func (p *scripted) Stream(context.Context, engine.Request) (<-chan engine.StreamChunk, error) {
	if p.i >= len(p.responses) {
		return nil, errors.New("scripted: out of responses")
	}
	r := p.responses[p.i]
	p.i++
	ch := make(chan engine.StreamChunk, 2)
	if r.Message.Text != "" {
		ch <- engine.StreamChunk{TextDelta: r.Message.Text}
	}
	ch <- engine.StreamChunk{Done: true, Response: r}
	close(ch)
	return ch, nil
}

type echoTool struct {
	risk  engine.RiskLevel
	calls int
}

func (t *echoTool) Name() string                              { return "echo" }
func (t *echoTool) Description() string                       { return "echo" }
func (t *echoTool) Schema() json.RawMessage                   { return json.RawMessage(`{"type":"object"}`) }
func (t *echoTool) Classify(json.RawMessage) engine.RiskLevel { return t.risk }
func (t *echoTool) Execute(context.Context, json.RawMessage) (engine.ToolResult, error) {
	t.calls++
	return engine.ToolResult{Content: "echoed"}, nil
}

// harness runs a model without a terminal: messages the engine would send to
// the program are fed straight back through Update.
type harness struct {
	m    *model
	sent []tea.Msg
}

func newHarness(t *testing.T, prov engine.Provider, tool *echoTool) *harness {
	t.Helper()
	reg := engine.NewRegistry()
	if tool != nil {
		if err := reg.RegisterTool(tool); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel(context.Background(), Config{
		Provider: prov, ProviderName: "scripted", Model: "m", Registry: reg,
		Workspace: "/w", Version: "test", System: "sys",
	})
	h := &harness{m: m}
	m.send = func(msg tea.Msg) { h.sent = append(h.sent, msg) }
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return h
}

// submit types text, presses enter, runs the engine command synchronously,
// replays whatever the engine sent, and applies the completion.
func (h *harness) submit(text string) {
	h.m.input.SetValue(text)
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		return
	}
	done := cmd()
	if batch, ok := done.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c == nil {
				continue
			}
			if msg := c(); msg != nil {
				if _, isDone := msg.(runDoneMsg); isDone {
					done = msg
				}
			}
		}
	}
	for _, msg := range h.sent {
		h.m.Update(msg)
	}
	h.sent = nil
	h.m.Update(done)
}

func (h *harness) transcript() string { return h.m.render() }

func TestTurnStreamsAndSettles(t *testing.T) {
	tool := &echoTool{}
	prov := &scripted{responses: []*engine.Response{
		{Message: engine.Message{Role: engine.RoleAssistant, Text: "looking", ToolCalls: []engine.ToolCall{{ID: "c1", Name: "echo", Input: json.RawMessage(`{"path":"x"}`)}}}, StopReason: engine.StopToolUse},
		{Message: engine.Message{Role: engine.RoleAssistant, Text: "all done"}, StopReason: engine.StopEndTurn},
	}}
	h := newHarness(t, prov, tool)
	h.submit("do the thing")
	out := h.transcript()
	for _, want := range []string{"do the thing", "looking", "echo", "path=x", "echoed", "all done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("transcript missing %q:\n%s", want, out)
		}
	}
	if tool.calls != 1 || h.m.running || len(h.m.sess.History) != 4 {
		t.Fatalf("calls=%d running=%v history=%d", tool.calls, h.m.running, len(h.m.sess.History))
	}
	if h.m.title != "do the thing" {
		t.Fatalf("title = %q", h.m.title)
	}
}

func TestGateDeclineHaltsTurn(t *testing.T) {
	tool := &echoTool{risk: engine.RiskDestructive}
	prov := &scripted{responses: []*engine.Response{
		{Message: engine.Message{Role: engine.RoleAssistant, ToolCalls: []engine.ToolCall{{ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)}}}, StopReason: engine.StopToolUse},
	}}
	h := newHarness(t, prov, tool)
	h.m.cfg.Registry.RegisterAdapter(gate{})
	// The engine blocks on the reply channel; answer it from a goroutine that
	// waits for the confirm to be sent, as the UI would on a keypress.
	h.m.send = func(msg tea.Msg) {
		if c, ok := msg.(confirmMsg); ok {
			c.reply <- false
			return
		}
		h.sent = append(h.sent, msg)
	}
	h.submit("delete it")
	if tool.calls != 0 {
		t.Fatalf("declined tool ran %d times", tool.calls)
	}
	if !strings.Contains(h.transcript(), "declined") && !strings.Contains(h.transcript(), "halted") {
		t.Fatalf("transcript should show the decline:\n%s", h.transcript())
	}
}

type gate struct{}

func (gate) Name() string  { return "gate" }
func (gate) Priority() int { return -1000 }
func (gate) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	if sc.PendingToolCall == nil || sc.PendingRisk < engine.RiskHigh {
		return nil, nil
	}
	return &engine.StepDirective{Kind: engine.DirectiveConfirm, Confirm: &engine.ConfirmRequest{Action: sc.PendingToolCall.Name, Risk: sc.PendingRisk}}, nil
}
func (gate) AfterStep(context.Context, *engine.StepResult) error { return nil }

func TestSlashCommands(t *testing.T) {
	h := newHarness(t, &scripted{}, &echoTool{})
	h.submit("/tools")
	if !strings.Contains(h.transcript(), "tools: echo") {
		t.Fatalf("/tools output missing:\n%s", h.transcript())
	}
	h.submit("/model other")
	if h.m.cfg.Model != "other" {
		t.Fatalf("model = %q", h.m.cfg.Model)
	}
	h.submit("/yes")
	if !h.m.autoYes {
		t.Fatal("/yes should enable auto-approve")
	}
	h.submit("/bogus")
	if !strings.Contains(h.transcript(), "unknown command") {
		t.Fatalf("unknown command not reported:\n%s", h.transcript())
	}
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/quit")})
	_ = cmd
	h.m.input.SetValue("/quit")
	_, cmd = h.m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/quit should return a command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("/quit should quit")
	}
}

func TestProviderErrorIsShown(t *testing.T) {
	h := newHarness(t, &scripted{}, nil)
	h.submit("hello")
	if !strings.Contains(h.transcript(), "out of responses") || h.m.running {
		t.Fatalf("error not surfaced:\n%s", h.transcript())
	}
}
