// SPDX-License-Identifier: Apache-2.0

package anthropic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	antsdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/hordruma/spoon/internal/engine"
)

func TestGenerateNormalisesToolUse(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"Checking."},{"type":"tool_use","id":"toolu_1","name":"fs","input":{"op":"read","path":"main.go"}}],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":9}}`)
	}))
	defer srv.Close()

	p := New("test-key", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	resp, err := p.Generate(context.Background(), engine.Request{
		System: "system", Model: "claude-test", MaxTokens: 128,
		Messages: []engine.Message{{Role: engine.RoleUser, Text: "read main.go"}},
		Tools:    []engine.ToolSpec{{Name: "fs", Description: "files", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if body["model"] != "claude-test" {
		t.Errorf("wire model = %v", body["model"])
	}
	if resp.StopReason != engine.StopToolUse || resp.Message.Text != "Checking." {
		t.Errorf("response = %+v", resp)
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d", len(resp.Message.ToolCalls))
	}
	call := resp.Message.ToolCalls[0]
	if call.ID != "toolu_1" || call.Name != "fs" || string(call.Input) != `{"op":"read","path":"main.go"}` {
		t.Errorf("tool call = %+v", call)
	}
}

func TestBuildParamsRoundTripsToolTurns(t *testing.T) {
	params, err := buildParams(engine.Request{Model: "claude-test", MaxTokens: 64, Messages: []engine.Message{
		{Role: engine.RoleAssistant, Text: "reading", ToolCalls: []engine.ToolCall{{ID: "toolu_1", Name: "fs", Input: json.RawMessage(`{"path":"x"}`)}}},
		{Role: engine.RoleTool, ToolResults: []engine.ToolResult{{CallID: "toolu_1", Content: "contents", IsError: true}}},
	}})
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Messages) != 2 || wire.Messages[0].Role != "assistant" || wire.Messages[1].Role != "user" {
		t.Fatalf("messages = %s", raw)
	}
	if wire.Messages[0].Content[1]["type"] != "tool_use" || wire.Messages[1].Content[0]["type"] != "tool_result" {
		t.Errorf("wire = %s", raw)
	}
	if wire.Messages[1].Content[0]["is_error"] != true {
		t.Errorf("tool error missing: %s", raw)
	}
}

func TestAccumulatedStreamReassemblesToolJSON(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"id":"msg_s","type":"message","role":"assistant","model":"claude-test","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_s","name":"fs","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"x\"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":7}}`,
		`{"type":"message_stop"}`,
	}
	var msg antsdk.Message
	for _, raw := range events {
		var event antsdk.MessageStreamEventUnion
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatalf("event unmarshal: %v", err)
		}
		if err := msg.Accumulate(event); err != nil {
			t.Fatalf("accumulate: %v", err)
		}
	}
	resp, err := toResponse(msg)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Text != "Hi" || len(resp.Message.ToolCalls) != 1 || string(resp.Message.ToolCalls[0].Input) != `{"path":"x"}` {
		t.Errorf("response = %+v", resp)
	}
}

func TestMapStopReason(t *testing.T) {
	cases := map[string]engine.StopReason{
		"end_turn":                      engine.StopEndTurn,
		"stop_sequence":                 engine.StopEndTurn,
		"tool_use":                      engine.StopToolUse,
		"max_tokens":                    engine.StopMaxTokens,
		"refusal":                       engine.StopRefusal,
		"model_context_window_exceeded": engine.StopContextExceeded,
		"pause_turn":                    engine.StopPauseTurn,
		"something_new":                 engine.StopOther,
	}
	for in, want := range cases {
		if got := mapStopReason(in); got != want {
			t.Errorf("%q => %q, want %q", in, got, want)
		}
	}
}

// A run of consecutive user-mapped messages (tool results, then an adapter
// injection appended as RoleUser) must collapse into one user message so the
// wire request keeps strictly alternating roles.
func TestToMessageParamsMergesConsecutiveUserRoles(t *testing.T) {
	cases := []struct {
		name    string
		history []engine.Message
	}{
		{
			// Gate-1 shape: injection appended after the tool-result message.
			name: "tool result then injection",
			history: []engine.Message{
				{Role: engine.RoleUser, Text: "go"},
				{Role: engine.RoleAssistant, ToolCalls: []engine.ToolCall{{ID: "toolu_1", Name: "fs", Input: json.RawMessage(`{"path":"x"}`)}}},
				{Role: engine.RoleTool, ToolResults: []engine.ToolResult{{CallID: "toolu_1", Content: "contents"}}},
				{Role: engine.RoleUser, Text: "stay on task"},
			},
		},
		{
			// Gate-2 shape: injection appended before the tool-result message.
			name: "injection then tool result",
			history: []engine.Message{
				{Role: engine.RoleUser, Text: "go"},
				{Role: engine.RoleAssistant, ToolCalls: []engine.ToolCall{{ID: "toolu_1", Name: "fs", Input: json.RawMessage(`{"path":"x"}`)}}},
				{Role: engine.RoleUser, Text: "stay on task"},
				{Role: engine.RoleTool, ToolResults: []engine.ToolResult{{CallID: "toolu_1", Content: "contents"}}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params, err := buildParams(engine.Request{Model: "claude-test", MaxTokens: 64, Messages: tc.history})
			if err != nil {
				t.Fatalf("buildParams: %v", err)
			}
			raw, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Messages []struct {
					Role    string           `json:"role"`
					Content []map[string]any `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			if len(wire.Messages) != 3 {
				t.Fatalf("want 3 wire messages, got %d: %s", len(wire.Messages), raw)
			}
			for i, want := range []string{"user", "assistant", "user"} {
				if wire.Messages[i].Role != want {
					t.Fatalf("roles do not alternate: message %d role %q, want %q: %s", i, wire.Messages[i].Role, want, raw)
				}
			}
			final := wire.Messages[2].Content
			if len(final) != 2 {
				t.Fatalf("want merged user message with 2 blocks, got %d: %s", len(final), raw)
			}
			if final[0]["type"] != "tool_result" {
				t.Errorf("tool_result must come first in the merged message: %s", raw)
			}
			if final[1]["type"] != "text" || final[1]["text"] != "stay on task" {
				t.Errorf("injection text missing from merged message: %s", raw)
			}
		})
	}
}

// Cache breakpoints go on the last system block and on the final message's last
// content block so the loop reuses the transcript prefix each step.
func TestBuildParamsSetsCacheControlBreakpoints(t *testing.T) {
	params, err := buildParams(engine.Request{
		System: "system prompt", Model: "claude-test", MaxTokens: 64,
		Messages: []engine.Message{
			{Role: engine.RoleUser, Text: "go"},
			{Role: engine.RoleAssistant, ToolCalls: []engine.ToolCall{{ID: "toolu_1", Name: "fs", Input: json.RawMessage(`{}`)}}},
			{Role: engine.RoleTool, ToolResults: []engine.ToolResult{{CallID: "toolu_1", Content: "ok"}}},
		},
	})
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		System []struct {
			CacheControl map[string]any `json:"cache_control"`
		} `json:"system"`
		Messages []struct {
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.System) == 0 || wire.System[len(wire.System)-1].CacheControl["type"] != "ephemeral" {
		t.Errorf("last system block missing ephemeral cache_control: %s", raw)
	}
	last := wire.Messages[len(wire.Messages)-1].Content
	cc, ok := last[len(last)-1]["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" {
		t.Errorf("final message's last block missing ephemeral cache_control: %s", raw)
	}
	// Earlier blocks must NOT carry breakpoints (only 4 are allowed per request).
	if _, has := wire.Messages[0].Content[0]["cache_control"]; has {
		t.Errorf("unexpected cache_control on earlier message: %s", raw)
	}
}
