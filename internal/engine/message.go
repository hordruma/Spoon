// SPDX-License-Identifier: Apache-2.0

// Package engine defines Spoon's core agent-loop contracts: the provider-neutral
// conversation model, the Tool/Provider/Adapter interfaces, the step-directive
// protocol adapters use to shape a turn, and the loop that ties them together.
//
// These types are the frozen interface surface the rest of the codebase builds
// against (providers, tools, adapters, router). Keep this package dependency-light
// (stdlib + internal/session + internal/events only) so it never forms an import
// cycle with the subsystems that depend on it.
package engine

import "encoding/json"

// Role identifies the author of a Message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one turn in a conversation, in a form independent of any provider's
// wire format. A single assistant Message may carry both Text and ToolCalls; a
// tool-role Message carries ToolResults answering earlier calls.
type Message struct {
	Role        Role
	Text        string
	ToolCalls   []ToolCall
	ToolResults []ToolResult
	// Origin names who authored a user-role message when it was not the
	// person: "adapter" for profile scaffolding, "engine" for loop recovery
	// (continue after truncation, idle nudge). Providers ignore it; front ends
	// use it to render such messages as notes rather than as the user's words.
	Origin string `json:",omitempty"`
}

// ToolCall is the provider-neutral representation of a model's request to invoke
// a tool.
//
// This type exists to absorb the load-bearing cross-provider divergence
// (IMPLEMENTATION_PLAN §1): Anthropic delivers a tool_use content block with
// pre-parsed input; OpenAI-style APIs deliver a tool_calls array whose arguments
// are a JSON *string* fragmented across streaming deltas; weak local models may
// emit malformed/partial JSON or narrate calls in prose. Every Provider
// implementation is responsible for normalising its wire format into this shape:
// a stable ID, a Name, and Input as already-reassembled raw JSON.
type ToolCall struct {
	// ID is the provider-assigned identifier for this call, echoed back on the
	// matching ToolResult so multi-call turns can be correlated.
	ID string
	// Name is the tool to invoke; must match a registered Tool's Name().
	Name string
	// Input is the tool arguments as raw JSON, reassembled from whatever
	// fragmented/streamed form the provider used.
	Input json.RawMessage
}

// ToolResult is the outcome of executing a ToolCall, fed back to the model.
//
// IsError distinguishes a *tool-level* error the model should see and react to
// (e.g. "file not found") from an infrastructure failure. Infrastructure
// failures are returned as a Go error and trigger fail-loud (the loop halts);
// they are never smuggled back as an IsError result.
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
}
