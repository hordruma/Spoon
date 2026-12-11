// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/profile/store"
)

type fakeSink struct {
	rows []store.Intervention
	err  error
}

func (f *fakeSink) AddIntervention(_ context.Context, in store.Intervention) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.rows = append(f.rows, in)
	return int64(len(f.rows)), nil
}

func TestRecorderMapsEvents(t *testing.T) {
	sink := &fakeSink{}
	rec := New(sink, "reference", "sess-1")
	bus := events.New(16)
	ch, _ := bus.Subscribe()
	done := make(chan struct{})
	go func() { rec.Consume(context.Background(), ch); close(done) }()

	now := time.Unix(100, 0)
	bus.Publish(events.Event{Type: "adapter.inject", Source: "verification", Time: now})
	bus.Publish(events.Event{Type: "adapter.cooldown", Source: "impulsivity-guard", Time: now})
	bus.Publish(events.Event{Type: "adapter.declined", Source: "cli-risk-gate", Time: now, Data: map[string]any{"tool": "git"}})
	bus.Publish(events.Event{Type: "gate.approved", Source: "cli-risk-gate", Time: now, Data: map[string]any{"tool": "git"}})
	bus.Publish(events.Event{Type: "tool.error", Source: "shell", Time: now})
	bus.Publish(events.Event{Type: "provider.response", Source: "anthropic", Time: now, Data: map[string]any{"stop": "end_turn", "tool_calls": 0}})
	bus.Publish(events.Event{Type: "tool.exec", Source: "fs", Time: now}) // ignored
	bus.Close()
	<-done

	if len(sink.rows) != 6 {
		t.Fatalf("want 6 recorded rows, got %d: %+v", len(sink.rows), sink.rows)
	}
	got := map[string]string{} // label -> kind
	for _, r := range sink.rows {
		got[r.Label] = r.Kind
	}
	if got["verification"] != store.InterventionKind || got["impulsivity-guard"] != store.InterventionKind {
		t.Errorf("adapter events must be interventions: %+v", got)
	}
	for _, label := range []string{"declined", "approved", "tool_error", "completed"} {
		if got[label] != store.OutcomeKind {
			t.Errorf("%q must be an outcome, got %q", label, got[label])
		}
	}
}

func TestRecorderRetainsPersistError(t *testing.T) {
	sink := &fakeSink{err: context.DeadlineExceeded}
	rec := New(sink, "p", "s")
	bus := events.New(4)
	ch, _ := bus.Subscribe()
	done := make(chan struct{})
	go func() { rec.Consume(context.Background(), ch); close(done) }()
	bus.Publish(events.Event{Type: "adapter.inject", Source: "verification", Time: time.Unix(1, 0)})
	bus.Close()
	<-done
	if rec.Err() == nil {
		t.Fatal("expected persist error to be retained")
	}
}
