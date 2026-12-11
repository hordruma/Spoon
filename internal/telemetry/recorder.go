// SPDX-License-Identifier: Apache-2.0

// Package telemetry records adaptation interventions and step outcomes from the
// engine event bus into the profile store, so `spoon stats` can answer "is this
// helping?" (IMPLEMENTATION_PLAN M8). It records only labels — adapter names,
// outcome names, tool names — never tool inputs/outputs or model content, so no
// secret leaks through this path.
package telemetry

import (
	"context"
	"time"

	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/profile/store"
)

// Sink persists telemetry records. The store satisfies it; tests use a fake.
type Sink interface {
	AddIntervention(ctx context.Context, in store.Intervention) (int64, error)
}

// Recorder maps bus events to store.Intervention rows for one run.
type Recorder struct {
	sink      Sink
	profileID string
	sessionID string
	lastErr   error
}

// New builds a Recorder that tags every record with profileID and sessionID.
func New(sink Sink, profileID, sessionID string) *Recorder {
	return &Recorder{sink: sink, profileID: profileID, sessionID: sessionID}
}

// Consume drains ch until it is closed (the bus is closed on run completion),
// persisting each relevant event. Persistence errors are best-effort: they are
// retained for Err() rather than aborting the run, since losing a telemetry row
// must never fail the user's task.
func (r *Recorder) Consume(ctx context.Context, ch <-chan events.Event) {
	for ev := range ch {
		rec, ok := r.record(ev)
		if !ok {
			continue
		}
		if _, err := r.sink.AddIntervention(ctx, rec); err != nil {
			r.lastErr = err
		}
	}
}

// Err returns the last persistence error, if any.
func (r *Recorder) Err() error { return r.lastErr }

// record maps one event to a telemetry row, reporting ok=false for events that
// carry no adaptation signal.
func (r *Recorder) record(ev events.Event) (store.Intervention, bool) {
	base := func(kind, label, detail string) store.Intervention {
		when := ev.Time
		if when.IsZero() {
			when = time.Now().UTC()
		}
		return store.Intervention{
			ProfileID: r.profileID, SessionID: r.sessionID,
			Kind: kind, Label: label, Detail: detail, OccurredAt: when,
		}
	}
	str := func(key string) string {
		if v, ok := ev.Data[key].(string); ok {
			return v
		}
		return ""
	}
	switch ev.Type {
	case "adapter.inject":
		return base(store.InterventionKind, ev.Source, "inject"), true
	case "adapter.cooldown":
		return base(store.InterventionKind, ev.Source, "cooldown"), true
	case "adapter.declined":
		return base(store.OutcomeKind, "declined", str("tool")), true
	case "gate.approved":
		return base(store.OutcomeKind, "approved", str("tool")), true
	case "tool.error":
		return base(store.OutcomeKind, "tool_error", ev.Source), true
	case "provider.truncated":
		return base(store.OutcomeKind, "truncated", ""), true
	case "provider.context_exhausted":
		return base(store.OutcomeKind, "context_exhausted", ""), true
	case "engine.idle_nudge":
		return base(store.InterventionKind, "engine", "idle_nudge"), true
	case "tool.unknown":
		return base(store.OutcomeKind, "unknown_tool", str("tool")), true
	case "engine.maxsteps":
		return base(store.OutcomeKind, "maxsteps", ""), true
	case "provider.response":
		// A clean end-of-turn (no tool calls requested) is a completed outcome.
		if str("stop") == "end_turn" && toolCalls(ev.Data) == 0 {
			return base(store.OutcomeKind, "completed", ""), true
		}
	}
	return store.Intervention{}, false
}

func toolCalls(data map[string]any) int {
	switch v := data["tool_calls"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}
