// SPDX-License-Identifier: Apache-2.0
package connectors

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/workload"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type rpcResponse struct {
	JSONRPC string `json:"jsonrpc"`
	// ID is always serialized (no omitempty): JSON-RPC 2.0 requires responses to
	// echo the request id, and a parse-error response must carry "id": null.
	ID     any       `json:"id"`
	Result any       `json:"result,omitempty"`
	Error  *rpcError `json:"error,omitempty"`
}
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func ServeMCP(in io.Reader, out io.Writer) error {
	return serveMCP(in, out, nil)
}

func ServeMCPWithStore(in io.Reader, out io.Writer, eventStore *store.Store) error {
	return serveMCP(in, out, eventStore)
}

func serveMCP(in io.Reader, out io.Writer, eventStore *store.Store) error {
	s := bufio.NewScanner(in)
	s.Buffer(make([]byte, 64*1024), 4<<20)
	enc := json.NewEncoder(out)
	for s.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(s.Bytes(), &req); err != nil {
			if e := enc.Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{-32700, "parse error"}}); e != nil {
				return e
			}
			continue
		}
		if req.ID == nil {
			continue
		}
		resp := handleRPC(req, eventStore)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	if err := s.Err(); err != nil {
		return fmt.Errorf("read MCP stream: %w", err)
	}
	return nil
}

func handleRPC(req rpcRequest, eventStore *store.Store) rpcResponse {
	r := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "ping":
		// JSON-RPC MCP ping: an empty result object is the expected reply. An
		// empty struct is used (not an empty map) so `omitempty` keeps "result":{}
		// instead of dropping the field.
		r.Result = struct{}{}
	case "initialize":
		r.Result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "spoon", "version": "0.1.0"}, "instructions": "Spoon preserves task difficulty while reducing coordination load. Use assess_load when project concurrency, blocked decisions, or context switching increases."}
	case "tools/list":
		tools := []any{map[string]any{"name": "assess_load", "description": "Assess cross-project coordination load and return a transparent support tier.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"activeProjects": map[string]any{"type": "integer"}, "runningAgents": map[string]any{"type": "integer"}, "blockedDecisions": map[string]any{"type": "integer"}, "contextSwitches": map[string]any{"type": "integer"}, "riskyActions": map[string]any{"type": "integer"}}, "additionalProperties": false}}}
		if eventStore != nil {
			tools = append(tools, map[string]any{"name": "record_event", "description": "Persist a real coding-engine lifecycle event, project state, work item, and attached evidence in Spoon.", "inputSchema": map[string]any{"type": "object", "required": []string{"host", "event"}, "properties": map[string]any{"host": map[string]any{"type": "string"}, "event": map[string]any{"type": "string"}, "sessionId": map[string]any{"type": "string"}, "turnId": map[string]any{"type": "string"}, "cwd": map[string]any{"type": "string"}, "toolName": map[string]any{"type": "string"}, "data": map[string]any{"type": "object"}}, "additionalProperties": false}})
		}
		r.Result = map[string]any{"tools": tools}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			r.Error = &rpcError{-32602, "invalid tool parameters"}
			break
		}
		if p.Name == "record_event" && eventStore != nil {
			var input struct {
				Host      string         `json:"host"`
				Event     string         `json:"event"`
				SessionID string         `json:"sessionId"`
				TurnID    string         `json:"turnId"`
				CWD       string         `json:"cwd"`
				ToolName  string         `json:"toolName"`
				Data      map[string]any `json:"data"`
			}
			if err := json.Unmarshal(p.Arguments, &input); err != nil || input.Host == "" || input.Event == "" {
				r.Error = &rpcError{-32602, "record_event requires host and event"}
				break
			}
			if input.Data == nil {
				input.Data = map[string]any{}
			}
			input.Data["event"] = input.Event
			result, err := PersistHook(context.Background(), eventStore, HookEvent{Host: input.Host, Event: input.Event, SessionID: input.SessionID, TurnID: input.TurnID, CWD: input.CWD, ToolName: input.ToolName, Raw: input.Data})
			if err != nil {
				r.Error = &rpcError{-32603, err.Error()}
				break
			}
			raw, _ := json.Marshal(result)
			r.Result = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}, "structuredContent": result}
			break
		}
		if p.Name != "assess_load" {
			r.Error = &rpcError{-32601, "unknown tool"}
			break
		}
		var signals workload.Signals
		if err := json.Unmarshal(p.Arguments, &signals); err != nil {
			r.Error = &rpcError{-32602, "invalid assess_load arguments"}
			break
		}
		assessment := workload.Assess(signals)
		raw, _ := json.Marshal(assessment)
		r.Result = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}, "structuredContent": assessment}
	default:
		r.Error = &rpcError{-32601, "method not found"}
	}
	return r
}
