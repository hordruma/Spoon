// SPDX-License-Identifier: Apache-2.0

package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	oai "github.com/openai/openai-go/v3"

	"github.com/hordruma/spoon/internal/engine"
)

// cannedToolCallResponse is a chat.completions body whose assistant message
// carries a single function tool_call with arguments delivered as a JSON *string*
// (the OpenAI wire encoding this provider must normalise).
const cannedToolCallResponse = `{
  "id": "chatcmpl-test-1",
  "object": "chat.completion",
  "created": 1700000000,
  "model": "gpt-4o-mini",
  "choices": [
    {
      "index": 0,
      "finish_reason": "tool_calls",
      "message": {
        "role": "assistant",
        "content": "",
        "tool_calls": [
          {
            "id": "call_abc123",
            "type": "function",
            "function": {
              "name": "read_file",
              "arguments": "{\"path\":\"main.go\",\"limit\":10}"
            }
          }
        ]
      }
    }
  ],
  "usage": {
    "prompt_tokens": 42,
    "completion_tokens": 7,
    "total_tokens": 49
  }
}`

// TestGenerateNormalisesToolCall drives Generate against an httptest server and
// asserts the tool_call is normalised into engine.ToolCall with the right ID/Name
// and an Input that unmarshals to the expected argument object.
func TestGenerateNormalisesToolCall(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, cannedToolCallResponse)
	}))
	defer srv.Close()

	p := New("test-key", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	temp := 0.2
	resp, err := p.Generate(context.Background(), engine.Request{
		System:      "you are a coding agent",
		Model:       "gpt-4o-mini",
		MaxTokens:   256,
		Temperature: &temp,
		Messages: []engine.Message{
			{Role: engine.RoleUser, Text: "read main.go"},
		},
		Tools: []engine.ToolSpec{
			{
				Name:        "read_file",
				Description: "Read a file",
				Schema:      json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("Generate returned error: %v", err)
	}

	// The SDK must have posted where we expect.
	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want POST", gotMethod)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("request path = %q, want /chat/completions", gotPath)
	}

	// buildParams coverage: the tool and model made it onto the wire request.
	if got, _ := gotBody["model"].(string); got != "gpt-4o-mini" {
		t.Errorf("request model = %q, want gpt-4o-mini", got)
	}
	if got := gotBody["max_completion_tokens"]; got != float64(256) {
		t.Errorf("request max_completion_tokens = %v, want 256", got)
	}
	if _, legacy := gotBody["max_tokens"]; legacy {
		t.Error("request unexpectedly contains deprecated max_tokens")
	}
	if tools, ok := gotBody["tools"].([]any); !ok || len(tools) != 1 {
		t.Errorf("request tools = %v, want exactly one tool", gotBody["tools"])
	}

	// Response normalisation.
	if resp.StopReason != engine.StopToolUse {
		t.Errorf("StopReason = %q, want %q", resp.StopReason, engine.StopToolUse)
	}
	if resp.Model != "gpt-4o-mini" {
		t.Errorf("Model = %q, want gpt-4o-mini", resp.Model)
	}
	if resp.Usage.InputTokens != 42 || resp.Usage.OutputTokens != 7 {
		t.Errorf("Usage = %+v, want {Input:42 Output:7}", resp.Usage)
	}

	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.Message.ToolCalls))
	}
	tc := resp.Message.ToolCalls[0]
	if tc.ID != "call_abc123" {
		t.Errorf("ToolCall.ID = %q, want call_abc123", tc.ID)
	}
	if tc.Name != "read_file" {
		t.Errorf("ToolCall.Name = %q, want read_file", tc.Name)
	}

	// Input must be the reassembled arguments as valid JSON.
	var args struct {
		Path  string `json:"path"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(tc.Input, &args); err != nil {
		t.Fatalf("ToolCall.Input is not valid JSON (%q): %v", string(tc.Input), err)
	}
	if args.Path != "main.go" || args.Limit != 10 {
		t.Errorf("decoded args = %+v, want {Path:main.go Limit:10}", args)
	}
}

// newChunk wraps a single choice delta into a stream chunk with the shared stream
// id and an optional finish_reason, matching how the OpenAI stream frames deltas.
func newChunk(id string, delta oai.ChatCompletionChunkChoiceDelta, finish string) oai.ChatCompletionChunk {
	return oai.ChatCompletionChunk{
		ID:    id,
		Model: "gpt-4o-mini",
		Choices: []oai.ChatCompletionChunkChoice{
			{Index: 0, Delta: delta, FinishReason: finish},
		},
	}
}

// deltaWithTool builds a delta carrying one tool-call argument fragment at index.
// The first fragment of a call sets id and name; later fragments pass "" for both
// and only carry the next argument slice, exactly as OpenAI streams them.
func deltaWithTool(index int64, callID, name, argFragment string) oai.ChatCompletionChunkChoiceDelta {
	d := oai.ChatCompletionChunkChoiceDelta{
		ToolCalls: []oai.ChatCompletionChunkChoiceDeltaToolCall{
			{
				Index: index,
				ID:    callID,
				Function: oai.ChatCompletionChunkChoiceDeltaToolCallFunction{
					Name:      name,
					Arguments: argFragment,
				},
			},
		},
	}
	if name != "" {
		d.Role = "assistant"
		d.ToolCalls[0].Type = "function"
	}
	return d
}

// deltaWithText builds a content-only delta.
func deltaWithText(role, content string) oai.ChatCompletionChunkChoiceDelta {
	return oai.ChatCompletionChunkChoiceDelta{Role: role, Content: content}
}

// TestStreamToolCallArgumentReassembly feeds fragmented tool-call argument deltas
// and asserts the accumulator + normalisation reassemble them into one complete
// JSON Input. This is the load-bearing behaviour of the OpenAI provider.
func TestStreamToolCallArgumentReassembly(t *testing.T) {
	const streamID = "chatcmpl-stream-1"
	chunks := []oai.ChatCompletionChunk{
		newChunk(streamID, deltaWithTool(0, "call_xyz", "read_file", `{"pa`), ""),
		newChunk(streamID, deltaWithTool(0, "", "", `th":"`), ""),
		newChunk(streamID, deltaWithTool(0, "", "", `x"}`), "tool_calls"),
	}

	resp, err := accumulateChunks(chunks)
	if err != nil {
		t.Fatalf("accumulateChunks returned error: %v", err)
	}

	if resp.StopReason != engine.StopToolUse {
		t.Errorf("StopReason = %q, want %q", resp.StopReason, engine.StopToolUse)
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.Message.ToolCalls))
	}
	tc := resp.Message.ToolCalls[0]
	if tc.ID != "call_xyz" {
		t.Errorf("ToolCall.ID = %q, want call_xyz", tc.ID)
	}
	if tc.Name != "read_file" {
		t.Errorf("ToolCall.Name = %q, want read_file", tc.Name)
	}
	if string(tc.Input) != `{"path":"x"}` {
		t.Fatalf("reassembled Input = %q, want %q", string(tc.Input), `{"path":"x"}`)
	}
	// And it must be genuinely valid JSON, not just the right bytes.
	var args map[string]string
	if err := json.Unmarshal(tc.Input, &args); err != nil {
		t.Fatalf("reassembled Input is not valid JSON: %v", err)
	}
	if args["path"] != "x" {
		t.Errorf("decoded path = %q, want x", args["path"])
	}
}

// TestStreamTextReassembly covers the content path: text deltas accumulate into
// Message.Text and a natural stop maps to StopEndTurn.
func TestStreamTextReassembly(t *testing.T) {
	const streamID = "chatcmpl-stream-2"
	chunks := []oai.ChatCompletionChunk{
		newChunk(streamID, deltaWithText("assistant", "Hello, "), ""),
		newChunk(streamID, deltaWithText("", "world"), ""),
		newChunk(streamID, deltaWithText("", "!"), "stop"),
	}

	resp, err := accumulateChunks(chunks)
	if err != nil {
		t.Fatalf("accumulateChunks returned error: %v", err)
	}
	if resp.Message.Text != "Hello, world!" {
		t.Errorf("Text = %q, want %q", resp.Message.Text, "Hello, world!")
	}
	if resp.StopReason != engine.StopEndTurn {
		t.Errorf("StopReason = %q, want %q", resp.StopReason, engine.StopEndTurn)
	}
	if len(resp.Message.ToolCalls) != 0 {
		t.Errorf("got %d tool calls, want 0", len(resp.Message.ToolCalls))
	}
}

// TestBuildParamsRoundTripsToolCallsAndResults exercises the other normalisation
// direction: assistant ToolCalls -> tool_calls with arguments as the raw JSON
// string, and tool ToolResults -> role:"tool" messages keyed by tool_call_id.
func TestBuildParamsRoundTripsToolCallsAndResults(t *testing.T) {
	p := New("test-key")
	params, err := p.buildParams(engine.Request{
		Model: "gpt-4o",
		Messages: []engine.Message{
			{
				Role: engine.RoleAssistant,
				Text: "let me read that",
				ToolCalls: []engine.ToolCall{
					{ID: "call_1", Name: "read_file", Input: json.RawMessage(`{"path":"x"}`)},
				},
			},
			{
				Role: engine.RoleTool,
				ToolResults: []engine.ToolResult{
					{CallID: "call_1", Content: "file contents"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("buildParams error: %v", err)
	}

	// Marshal the params and inspect the wire shape the SDK would send.
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role       string `json:"role"`
			Content    any    `json:"content"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if len(wire.Messages) != 2 {
		t.Fatalf("got %d messages, want 2", len(wire.Messages))
	}

	assistant := wire.Messages[0]
	if assistant.Role != "assistant" {
		t.Errorf("message[0].role = %q, want assistant", assistant.Role)
	}
	if len(assistant.ToolCalls) != 1 {
		t.Fatalf("assistant tool_calls = %d, want 1", len(assistant.ToolCalls))
	}
	if assistant.ToolCalls[0].ID != "call_1" {
		t.Errorf("tool_call id = %q, want call_1", assistant.ToolCalls[0].ID)
	}
	if assistant.ToolCalls[0].Function.Name != "read_file" {
		t.Errorf("tool_call name = %q, want read_file", assistant.ToolCalls[0].Function.Name)
	}
	// Arguments must be the raw JSON *string*, not a nested object.
	if assistant.ToolCalls[0].Function.Arguments != `{"path":"x"}` {
		t.Errorf("tool_call arguments = %q, want %q", assistant.ToolCalls[0].Function.Arguments, `{"path":"x"}`)
	}

	tool := wire.Messages[1]
	if tool.Role != "tool" {
		t.Errorf("message[1].role = %q, want tool", tool.Role)
	}
	if tool.ToolCallID != "call_1" {
		t.Errorf("tool message tool_call_id = %q, want call_1", tool.ToolCallID)
	}
}

// TestBuildParamsDefersUserBetweenToolCallAndResult pins the reorder for Gate-2
// adapter injections: a user message appended between an assistant tool_calls
// turn and its tool results must be emitted after the role:"tool" messages, or
// the API rejects the tool message as orphaned.
// An assistant message with no text and no tool calls (a truncated
// reasoning-only reply re-sent for continuation) must serialize with an empty
// string content, never null: Ollama rejects null content with a 400.
func TestBuildParamsEmptyAssistantHasStringContent(t *testing.T) {
	p := New("test-key")
	params, err := p.buildParams(engine.Request{
		Model: "gpt-4o",
		Messages: []engine.Message{
			{Role: engine.RoleUser, Text: "go"},
			{Role: engine.RoleAssistant},
			{Role: engine.RoleUser, Text: "continue"},
		},
	})
	if err != nil {
		t.Fatalf("buildParams error: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if len(wire.Messages) != 3 || wire.Messages[1].Role != "assistant" {
		t.Fatalf("unexpected wire messages: %s", raw)
	}
	if got, ok := wire.Messages[1].Content.(string); !ok || got != "" {
		t.Fatalf("empty assistant content = %#v, want \"\"", wire.Messages[1].Content)
	}
}

func TestBuildParamsDefersUserBetweenToolCallAndResult(t *testing.T) {
	p := New("test-key")
	params, err := p.buildParams(engine.Request{
		Model: "gpt-4o",
		Messages: []engine.Message{
			{Role: engine.RoleUser, Text: "go"},
			{Role: engine.RoleAssistant, ToolCalls: []engine.ToolCall{
				{ID: "call_1", Name: "read_file", Input: json.RawMessage(`{"path":"x"}`)},
			}},
			{Role: engine.RoleUser, Text: "stay on task"},
			{Role: engine.RoleTool, ToolResults: []engine.ToolResult{
				{CallID: "call_1", Content: "file contents"},
			}},
		},
	})
	if err != nil {
		t.Fatalf("buildParams error: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	var wire struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	roles := make([]string, len(wire.Messages))
	for i, m := range wire.Messages {
		roles[i] = m.Role
	}
	want := []string{"user", "assistant", "tool", "user"}
	if len(roles) != len(want) {
		t.Fatalf("got roles %v, want %v", roles, want)
	}
	for i := range want {
		if roles[i] != want[i] {
			t.Fatalf("got roles %v, want %v", roles, want)
		}
	}
	if wire.Messages[3].Content != "stay on task" {
		t.Errorf("deferred injection text lost: %v", wire.Messages[3].Content)
	}
}

// TestNaming confirms the configured backend name is reported and OpenRouter is
// wired to the right defaults.
func TestNaming(t *testing.T) {
	if got := New("k").Name(); got != "openai" {
		t.Errorf("New().Name() = %q, want openai", got)
	}
	if got := NewOpenRouter("k").Name(); got != "openrouter" {
		t.Errorf("NewOpenRouter().Name() = %q, want openrouter", got)
	}
	if got := New("k", WithName("custom")).Name(); got != "custom" {
		t.Errorf("WithName override = %q, want custom", got)
	}
	if got := NewDeepSeek("k").Name(); got != "deepseek" {
		t.Errorf("NewDeepSeek().Name() = %q, want deepseek", got)
	}
	if got := NewOllama().Name(); got != "ollama" {
		t.Errorf("NewOllama().Name() = %q, want ollama", got)
	}
	if got := NewLlamaServer().Name(); got != "llama-server" {
		t.Errorf("NewLlamaServer().Name() = %q, want llama-server", got)
	}
}

// TestMapStopReason pins the finish_reason folding.
func TestMapStopReason(t *testing.T) {
	cases := map[string]engine.StopReason{
		"tool_calls":     engine.StopToolUse,
		"function_call":  engine.StopToolUse,
		"stop":           engine.StopEndTurn,
		"length":         engine.StopMaxTokens,
		"content_filter": engine.StopRefusal,
		"":               engine.StopOther,
	}
	for in, want := range cases {
		if got := mapStopReason(in); got != want {
			t.Errorf("mapStopReason(%q) = %q, want %q", in, got, want)
		}
	}
}
