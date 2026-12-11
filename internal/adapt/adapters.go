// SPDX-License-Identifier: Apache-2.0

package adapt

import (
	"context"
	"fmt"
	"time"

	"github.com/hordruma/spoon/internal/engine"
)

// Priorities order BeforeStep execution (lower runs earlier). Matches the chain
// documented on engine.Adapter: verification/impulsivity < attention < initiation.
//
// Impulsivity runs before the CLI risk gate (priority -1000): a Confirm/Halt
// short-circuits the chain, so if the risk gate ran first its confirmation on a
// destructive action would preempt the impulsivity cooldown entirely (the
// cooldown does not short-circuit, so running it first lets BOTH the pause and
// the gate apply — friction, then the decision).
const (
	prioImpulsivity  = -1100
	prioVerification = -800
	prioReAnchor     = -100
	prioInitiation   = 0
)

// -- verification -------------------------------------------------------------

// verificationAdapter is the highest-value pre-action adaptation
// (settled decision §0.3): for high task-monitoring support it primes the model,
// once at the start of the run, to run an explicit pre-action self-check that
// cites the specific files/lines/commands it is about to change. It adds no
// per-step friction, so it does not get in the way of strong machinery.
type verificationAdapter struct {
	need     float64
	injected bool
}

func (verificationAdapter) Name() string  { return "verification" }
func (verificationAdapter) Priority() int { return prioVerification }

func (a *verificationAdapter) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	// Prime once, at the pre-provider gate (no pending tool call).
	if a.injected || sc.PendingToolCall != nil {
		return nil, nil
	}
	a.injected = true
	return &engine.StepDirective{
		Kind:   engine.DirectiveInject,
		Source: a.Name(),
		Reason: "verification scaffolding is enabled from your profile",
		Inject: "Before any commit, push, deletion, or other irreversible action, first state plainly: (1) exactly which files, lines, or commands the action affects, and (2) what could go wrong. Verify those specific changes, then proceed with the action in the same turn; stating the check is not a reason to stop.",
	}, nil
}

func (verificationAdapter) AfterStep(context.Context, *engine.StepResult) error { return nil }

// -- initiation ---------------------------------------------------------------

// initiationAdapter scaffolds task start for high initiation support: it injects,
// once, a directive to name and take the single smallest concrete first step
// before broader planning.
type initiationAdapter struct {
	need     float64
	injected bool
}

func (initiationAdapter) Name() string  { return "initiation" }
func (initiationAdapter) Priority() int { return prioInitiation }

func (a *initiationAdapter) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	if a.injected || sc.PendingToolCall != nil {
		return nil, nil
	}
	a.injected = true
	return &engine.StepDirective{
		Kind:   engine.DirectiveInject,
		Source: a.Name(),
		Reason: "next-action anchoring is enabled from your profile",
		Inject: "Begin by naming the single smallest concrete first step, then take that step now, in this same turn, using a tool. Do not end your turn after only naming it, and do not front-load a long plan.",
	}, nil
}

func (initiationAdapter) AfterStep(context.Context, *engine.StepResult) error { return nil }

// -- re-anchor (working memory) ----------------------------------------------

// reAnchorAdapter supports working-memory deployment: recap is drift-triggered,
// not ambient (settled decision §0.5). It re-injects a brief goal re-anchor after
// a fixed number of steps and immediately after a tool error, when context is
// most likely to have drifted.
type reAnchorAdapter struct {
	need         float64
	stepsSince   int
	errorPending bool
}

// reAnchorEvery is how many steps may pass before a routine re-anchor fires.
const reAnchorEvery = 4

func (reAnchorAdapter) Name() string  { return "re-anchor" }
func (reAnchorAdapter) Priority() int { return prioReAnchor }

func (a *reAnchorAdapter) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	if sc.PendingToolCall != nil {
		return nil, nil // only re-anchor at the pre-provider gate
	}
	if !a.errorPending && a.stepsSince < reAnchorEvery {
		return nil, nil
	}
	drift := a.errorPending
	a.stepsSince = 0
	a.errorPending = false
	reason := "context memory support is enabled from your profile"
	if drift {
		reason = "re-anchoring after an error"
	}
	return &engine.StepDirective{
		Kind:   engine.DirectiveInject,
		Source: a.Name(),
		Reason: reason,
		Inject: "Re-anchor: restate in one sentence the original goal and the concrete next step, then continue. If the last action failed, say what changed before retrying.",
	}, nil
}

func (a *reAnchorAdapter) AfterStep(_ context.Context, sr *engine.StepResult) error {
	a.stepsSince++
	if sr != nil && (sr.Err != nil || (sr.ToolResult != nil && sr.ToolResult.IsError)) {
		a.errorPending = true
	}
	return nil
}

// -- impulsivity --------------------------------------------------------------

// impulsivityAdapter adds neutral friction at the irreversible-action boundary
// only (settled decision §0.4): a short cooldown before a destructive tool call,
// scaled by support need. It never gates reversible work and never comments on
// the user's emotional state.
type impulsivityAdapter struct {
	need float64
}

func (impulsivityAdapter) Name() string  { return "impulsivity-guard" }
func (impulsivityAdapter) Priority() int { return prioImpulsivity }

// maxCooldown is the delay at full support need; it scales down with need.
const maxCooldown = 4 * time.Second

func (a *impulsivityAdapter) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	if sc.PendingToolCall == nil || sc.PendingRisk < engine.RiskDestructive {
		return nil, nil
	}
	cooldown := time.Duration(a.need * float64(maxCooldown))
	if cooldown <= 0 {
		return nil, nil
	}
	return &engine.StepDirective{
		Kind:     engine.DirectiveCooldown,
		Source:   a.Name(),
		Reason:   fmt.Sprintf("brief pause before a destructive %s action", sc.PendingToolCall.Name),
		Cooldown: cooldown,
	}, nil
}

func (impulsivityAdapter) AfterStep(context.Context, *engine.StepResult) error { return nil }
