// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/events"
)

// namedTool is a minimal tool with configurable identity and keywords.
type namedTool struct {
	name, desc string
	keywords   []string
}

func (t *namedTool) Name() string                       { return t.name }
func (t *namedTool) Description() string                { return t.desc }
func (t *namedTool) Schema() json.RawMessage            { return json.RawMessage(`{"type":"object"}`) }
func (t *namedTool) Classify(json.RawMessage) RiskLevel { return RiskLow }
func (t *namedTool) Keywords() []string                 { return t.keywords }
func (t *namedTool) Execute(context.Context, json.RawMessage) (ToolResult, error) {
	return ToolResult{Content: "ran " + t.name}, nil
}

func TestDeferredToolsStayOutOfSpecsUntilResolved(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterTool(&namedTool{name: "core", desc: "always on"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterDeferredTool(&namedTool{name: "shot", desc: "take a browser screenshot", keywords: []string{"screenshot", "browser"}}); err != nil {
		t.Fatal(err)
	}
	names := func(specs []ToolSpec) string {
		out := make([]string, 0, len(specs))
		for _, s := range specs {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(reg.ToolSpecs()); got != "core" {
		t.Fatalf("active specs = %s, want core only", got)
	}
	if got := names(reg.DeferredSpecs()); got != "shot" {
		t.Fatalf("deferred specs = %s", got)
	}
	if matched := reg.FindTools("browser screenshot", 5); len(matched) != 1 || matched[0].Name != "shot" {
		t.Fatalf("FindTools matched %v", matched)
	}
	if got := names(reg.ToolSpecs()); got != "core,shot" {
		t.Fatalf("post-resolution specs = %s", got)
	}
}

func TestResolveActivatesDeferredOnDirectCall(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterDeferredTool(&namedTool{name: "shot", desc: "screenshot"}); err != nil {
		t.Fatal(err)
	}
	if _, activated, ok := reg.Resolve("shot"); !ok || !activated {
		t.Fatalf("first resolve: activated=%v ok=%v", activated, ok)
	}
	if _, activated, ok := reg.Resolve("shot"); !ok || activated {
		t.Fatalf("second resolve should not re-activate: activated=%v ok=%v", activated, ok)
	}
	if _, _, ok := reg.Resolve("ghost"); ok {
		t.Fatal("unknown tool resolved")
	}
}

func TestConflictsSurfaceOverlapsAndCase(t *testing.T) {
	reg := NewRegistry()
	for _, tool := range []Tool{
		&namedTool{name: "search", desc: "grep", keywords: []string{"grep", "glob"}},
		&namedTool{name: "ripgrep", desc: "fast grep", keywords: []string{"grep"}},
		&namedTool{name: "Search", desc: "cased twin"},
	} {
		if err := reg.RegisterDeferredTool(tool); err != nil {
			t.Fatal(err)
		}
	}
	conflicts := reg.Conflicts()
	kinds := map[string]int{}
	for _, c := range conflicts {
		kinds[c.Kind]++
	}
	if kinds["keyword-overlap"] != 1 {
		t.Fatalf("keyword-overlap = %d, conflicts: %+v", kinds["keyword-overlap"], conflicts)
	}
	if kinds["name-case"] != 1 {
		t.Fatalf("name-case = %d, conflicts: %+v", kinds["name-case"], conflicts)
	}
}

func TestFinderToolActivatesMatches(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterDeferredTool(&namedTool{name: "shot", desc: "take a browser screenshot", keywords: []string{"screenshot"}}); err != nil {
		t.Fatal(err)
	}
	finder := reg.FinderTool()
	if err := reg.RegisterTool(finder); err != nil {
		t.Fatal(err)
	}
	result, err := finder.Execute(context.Background(), json.RawMessage(`{"query":"screenshot"}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || !strings.Contains(result.Content, "shot") {
		t.Fatalf("finder result: %+v", result)
	}
	specs := reg.ToolSpecs()
	if len(specs) != 2 {
		t.Fatalf("active after find = %d", len(specs))
	}
	miss, err := finder.Execute(context.Background(), json.RawMessage(`{"query":"quantum flux"}`))
	if err != nil {
		t.Fatal(err)
	}
	if miss.IsError {
		t.Fatalf("no-match should be informative, not an error: %+v", miss)
	}
}

// The model can call a deferred tool directly without a find_tool round trip;
// the loop resolves it and the call executes.
func TestRun_DirectCallResolvesDeferredTool(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterDeferredTool(&namedTool{name: "shot", desc: "screenshot"}); err != nil {
		t.Fatal(err)
	}
	prov := &scriptedProvider{responses: []*Response{
		{Message: Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "c1", Name: "shot", Input: json.RawMessage(`{}`)},
		}}, StopReason: StopToolUse},
		{Message: Message{Role: RoleAssistant, Text: "done"}, StopReason: StopEndTurn},
	}}
	bus := events.New(8)
	ch, unsub := bus.Subscribe()
	resolved := make(chan bool, 1)
	go func() {
		for ev := range ch {
			if ev.Type == "tool.resolved" {
				resolved <- true
				return
			}
		}
	}()
	e := New(prov, reg, bus, Options{Now: fixedClock(), Sleep: func(time.Duration) {}})
	sess := newSession()
	if err := e.Run(context.Background(), sess); err != nil {
		t.Fatal(err)
	}
	unsub()
	select {
	case <-resolved:
	case <-time.After(time.Second):
		t.Fatal("tool.resolved event never emitted")
	}
	last := sess.History[len(sess.History)-1]
	if last.Text != "done" {
		t.Fatalf("run did not complete: %+v", last)
	}
}
