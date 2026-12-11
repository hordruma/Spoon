// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hordruma/spoon/internal/engine"
)

// ScriptedProvider is an offline [engine.Provider] that replays a fixed sequence
// of canned responses, one per Generate call. It lets the eval harness (and CI)
// exercise the full engine loop deterministically without an API key or network.
// It is modelled on the scriptedProvider in internal/engine/loop_test.go and
// doubles as the reference for how a real provider hands normalised tool calls
// back to the loop.
//
// Fail-loud: running past the end of the script is an error, not a silent stop —
// a fixture whose script is too short (or whose tool calls didn't end the turn)
// should surface loudly rather than look like a clean completion.
type ScriptedProvider struct {
	name      string
	responses []*engine.Response
	i         int
}

var _ engine.Provider = (*ScriptedProvider)(nil)

// NewScriptedProvider builds a provider that returns the given responses in
// order.
func NewScriptedProvider(responses ...*engine.Response) *ScriptedProvider {
	return &ScriptedProvider{name: "scripted", responses: responses}
}

// Name identifies the provider for logging and events.
func (p *ScriptedProvider) Name() string { return p.name }

// Generate returns the next canned response.
func (p *ScriptedProvider) Generate(ctx context.Context, _ engine.Request) (*engine.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.i >= len(p.responses) {
		return nil, fmt.Errorf("scripted provider: ran out of responses after %d turns", len(p.responses))
	}
	r := p.responses[p.i]
	p.i++
	return r, nil
}

// Stream is unsupported: the eval harness only uses non-streaming Generate.
func (p *ScriptedProvider) Stream(context.Context, engine.Request) (<-chan engine.StreamChunk, error) {
	return nil, fmt.Errorf("scripted provider: streaming not supported")
}

// ToolCallStep builds an assistant response that requests a single tool call and
// stops for tool use. input is marshalled to JSON; a marshalling failure panics
// because it can only be a programming error in a fixture definition (the input
// is a literal Go value known at authoring time).
func ToolCallStep(callID, tool string, input any) *engine.Response {
	raw, err := json.Marshal(input)
	if err != nil {
		panic(fmt.Sprintf("eval: marshal scripted tool input for %s: %v", tool, err))
	}
	return &engine.Response{
		Message: engine.Message{
			Role: engine.RoleAssistant,
			ToolCalls: []engine.ToolCall{
				{ID: callID, Name: tool, Input: raw},
			},
		},
		StopReason: engine.StopToolUse,
	}
}

// EndTurnStep builds an assistant response that ends the turn with final text.
func EndTurnStep(text string) *engine.Response {
	return &engine.Response{
		Message:    engine.Message{Role: engine.RoleAssistant, Text: text},
		StopReason: engine.StopEndTurn,
	}
}
