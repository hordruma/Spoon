// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
)

// RiskLevel classifies the blast radius of a concrete tool invocation. It is the
// primary input to the impulsivity/hyper-reactivity and verification adapters
// (IMPLEMENTATION_PLAN §3.3, §3.5): higher risk buys more friction and a stronger
// pre-approve self-check.
type RiskLevel int

const (
	// RiskLow is read-only or trivially reversible (read a file, git status).
	RiskLow RiskLevel = iota
	// RiskMedium writes within the workspace and is reversible (edit a file,
	// non-force commit).
	RiskMedium
	// RiskHigh writes outside the workspace or is hard to reverse (shell out,
	// network mutation).
	RiskHigh
	// RiskDestructive is irreversible and off the safety cliff: force-push,
	// rm -rf, DROP TABLE, history rewrite.
	RiskDestructive
)

// String renders a RiskLevel for logs, events, and user-facing confirmations.
func (r RiskLevel) String() string {
	switch r {
	case RiskLow:
		return "low"
	case RiskMedium:
		return "medium"
	case RiskHigh:
		return "high"
	case RiskDestructive:
		return "destructive"
	default:
		return "unknown"
	}
}

// Tool is an action the agent can invoke.
//
// Risk is computed per-invocation rather than stored as a static field because
// it is argument-dependent: `git push` is RiskMedium but `git push --force` is
// RiskDestructive; `rm file` is RiskMedium but `rm -rf /` is RiskDestructive.
// The loop calls Classify before Execute and hands the result to the adapters so
// they can gate the specific call, not the tool in the abstract.
type Tool interface {
	// Name is the identifier the model uses to call the tool; must be unique
	// within a Registry and must match ToolCall.Name.
	Name() string
	// Description is the natural-language summary exposed to the model.
	Description() string
	// Schema is the JSON Schema for the tool's input arguments, exposed to the
	// provider so the model can form well-typed calls.
	Schema() json.RawMessage
	// Classify inspects concrete arguments and returns their risk. It must be
	// pure and side-effect-free (it runs before any confirmation gate).
	Classify(input json.RawMessage) RiskLevel
	// Execute runs the tool and returns its result. It MUST honour ctx
	// cancellation. A returned error is an infrastructure failure and triggers
	// fail-loud; a tool-level error the model should see goes in the returned
	// ToolResult with IsError=true. The loop fills in ToolResult.CallID.
	Execute(ctx context.Context, input json.RawMessage) (ToolResult, error)
}

// ToolSpec is the schema-only projection of a Tool handed to a Provider. It
// carries no executable behaviour — providers only need the shape to let the
// model form calls.
type ToolSpec struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// SpecOf projects a Tool into the schema-only ToolSpec a Provider consumes.
func SpecOf(t Tool) ToolSpec {
	return ToolSpec{
		Name:        t.Name(),
		Description: t.Description(),
		Schema:      t.Schema(),
	}
}
