// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"time"

	"github.com/hordruma/spoon/internal/session"
)

// DirectiveKind enumerates what an adapter asks the loop to do before or after a
// step. The loop merges directives from all adapters: gating kinds compose
// most-restrictive-wins, injections accumulate.
type DirectiveKind int

const (
	// DirectiveProceed makes no change to the step.
	DirectiveProceed DirectiveKind = iota
	// DirectiveInject prepends guidance text to the step (e.g. a drift re-anchor
	// or a decomposed first micro-step).
	DirectiveInject
	// DirectiveConfirm pauses the loop and requires explicit user confirmation
	// before proceeding. This short-circuits the BeforeStep chain.
	DirectiveConfirm
	// DirectiveCooldown imposes friction (a delay / re-type gate) before the
	// step proceeds — used by the impulsivity adapter for risky ops.
	DirectiveCooldown
	// DirectiveHalt stops the loop entirely (fail-loud hard stop).
	DirectiveHalt
)

// StepDirective is an adapter's instruction to the loop.
//
// Framing rule (IMPLEMENTATION_PLAN §0.4): Reason and any surfaced text are
// strictly NEUTRAL. Spoon never nudges the user to "calm down / take a break" —
// for many ADHD users anger is self-motivation fuel and interrupting it is
// counterproductive. Directives add friction at the irreversible-action boundary
// and surface facts; they do not manage the user's emotional state.
type StepDirective struct {
	Kind     DirectiveKind
	Source   string // emitting adapter's Name(), for attribution and events
	Reason   string // neutral, human-facing explanation
	Inject   string // guidance text when Kind == DirectiveInject
	Cooldown time.Duration
	Confirm  *ConfirmRequest // populated when Kind == DirectiveConfirm
}

// ConfirmRequest carries the specifics surfaced to the user at a confirmation
// gate. The verification adapter populates Details with the actual risky lines
// rather than a vague "are you sure?".
type ConfirmRequest struct {
	Action  string
	Risk    RiskLevel
	Details string
}

// StepContext is the mutable view an adapter sees in BeforeStep. Adapters may
// read profile scores from the ledger and annotate the pending Request; when the
// step is about to run a model-requested tool, PendingToolCall and PendingRisk
// are set so verification/impulsivity adapters can gate the specific call.
type StepContext struct {
	Ledger          *session.Ledger
	Request         *Request
	PendingToolCall *ToolCall
	PendingRisk     RiskLevel
}

// StepResult is the completed outcome of a step, handed to AfterStep so adapters
// can record telemetry (e.g. regret feedback, completion tracking) and emit
// events.
type StepResult struct {
	Ledger     *session.Ledger
	Response   *Response
	ToolCall   *ToolCall
	ToolResult *ToolResult
	// Err is the fail-loud error that ended the step, if any.
	Err error
}

// Adapter observes and shapes each step of the agent loop
// (IMPLEMENTATION_PLAN §3.5). Adapters read the *deployment* axis of the profile
// (via the ledger) to decide how much to intervene, and emit events for the
// "is this helping?" stats dashboards.
//
// Priority orders BeforeStep execution, lower running earlier:
// verification/impulsivity < pacing/attention < initiation < recap. A lower-
// priority (earlier) adapter returning DirectiveConfirm/DirectiveHalt
// short-circuits the rest of the chain.
type Adapter interface {
	Name() string
	Priority() int
	// BeforeStep may return a directive to gate or annotate the step. Returning
	// (nil, nil) or a DirectiveProceed directive means "no intervention".
	BeforeStep(ctx context.Context, sc *StepContext) (*StepDirective, error)
	// AfterStep records the outcome of a completed step.
	AfterStep(ctx context.Context, sr *StepResult) error
}
