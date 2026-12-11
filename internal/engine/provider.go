// SPDX-License-Identifier: Apache-2.0

package engine

import "context"

// Usage captures token accounting from a single provider call. It feeds the
// model router's cost signal (IMPLEMENTATION_PLAN §3.6).
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// StopReason is a provider-normalised reason a generation ended.
type StopReason string

const (
	StopEndTurn         StopReason = "end_turn"         // model finished its turn
	StopToolUse         StopReason = "tool_use"         // model wants one or more tools run
	StopMaxTokens       StopReason = "max_tokens"       // hit the output budget
	StopRefusal         StopReason = "refusal"          // provider safety layer declined the request
	StopContextExceeded StopReason = "context_exceeded" // model context window exhausted
	StopPauseTurn       StopReason = "pause_turn"       // provider paused a long turn; re-send to continue
	StopOther           StopReason = "other"            // provider-specific; see RawStopReason
)

// Request is a provider-neutral generation request. Providers translate it into
// their own wire format; in particular each maps Tools into whatever tool/
// function-calling schema the provider expects.
type Request struct {
	System      string
	Messages    []Message
	Tools       []ToolSpec
	Model       string
	MaxTokens   int
	Temperature *float64 // nil = provider default
}

// Response is a provider's reply to a Request.
type Response struct {
	// Message is the assistant turn: text, tool calls, or both.
	Message    Message
	Usage      Usage
	Model      string
	StopReason StopReason
	// RawStopReason preserves the provider's unmapped stop reason string for
	// diagnostics, especially when StopReason is StopOther.
	RawStopReason string
}

// StreamChunk is an incremental piece of a streamed response. Consumers append
// TextDelta as it arrives; when Done is true, Response is fully populated
// (including reassembled tool calls) and the stream is finished.
type StreamChunk struct {
	TextDelta string
	Done      bool
	Response  *Response
}

// Provider is a model backend (Anthropic, OpenAI, OpenRouter, Ollama, ...).
//
// Every implementation is responsible for normalising its provider-specific wire
// format — especially the divergent tool-call encodings described on ToolCall —
// into the neutral types in this package.
//
// Fail-loud contract (IMPLEMENTATION_PLAN §0.8): on any error a Provider returns
// it directly. It MUST NOT silently retry, fall back to another model, or switch
// providers. Recovery decisions belong to the loop and the router, not the
// provider.
type Provider interface {
	// Name identifies the provider for routing, logging, and events.
	Name() string
	// Generate performs a single non-streaming completion.
	Generate(ctx context.Context, req Request) (*Response, error)
	// Stream performs a streaming completion, delivering chunks on the returned
	// channel until a chunk with Done=true. The channel is closed after the
	// final chunk. On setup failure Stream returns an error and no channel.
	Stream(ctx context.Context, req Request) (<-chan StreamChunk, error)
}
