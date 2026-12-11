// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// finderTool is the meta-tool that makes the deferred tier reachable: the
// model describes what it needs, matching deferred tools activate, and their
// schemas appear on the next step. It lives on the Registry because resolution
// is registry state.
type finderTool struct{ registry *Registry }

// FinderTool returns the find_tool meta-tool bound to this registry. Callers
// register it (as a core tool) when the registry holds deferred tools.
func (r *Registry) FinderTool() Tool { return &finderTool{registry: r} }

func (f *finderTool) Name() string { return "find_tool" }
func (f *finderTool) Description() string {
	return "Search the registry of additional tools by capability keywords (e.g. \"take a screenshot\", \"query database\"). Matching tools become callable on your next step. Use this when no currently available tool fits the task."
}

func (f *finderTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["query"],
  "properties": {
    "query": {"type": "string", "description": "capability keywords describing the tool you need"},
    "max_results": {"type": "integer", "minimum": 1, "maximum": 20, "description": "maximum matches to activate (default 5)"}
  }
}`)
}

func (f *finderTool) Classify(json.RawMessage) RiskLevel { return RiskLow }

func (f *finderTool) Execute(_ context.Context, input json.RawMessage) (ToolResult, error) {
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return ToolResult{Content: fmt.Sprintf("invalid find_tool input: %v", err), IsError: true}, nil
	}
	if strings.TrimSpace(args.Query) == "" {
		return ToolResult{Content: "find_tool requires a non-empty query", IsError: true}, nil
	}
	matches := f.registry.FindTools(args.Query, args.MaxResults)
	if len(matches) == 0 {
		deferred := f.registry.DeferredSpecs()
		names := make([]string, 0, len(deferred))
		for _, spec := range deferred {
			names = append(names, spec.Name)
		}
		if len(names) == 0 {
			return ToolResult{Content: "No additional tools matched and none remain deferred; the currently available tools are everything registered."}, nil
		}
		return ToolResult{Content: "No tools matched that query. Still-deferred tools: " + strings.Join(names, ", ") + ". Try different capability keywords."}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d tool(s) matched and are now callable:\n", len(matches))
	for _, spec := range matches {
		fmt.Fprintf(&b, "- %s: %s\n", spec.Name, spec.Description)
	}
	return ToolResult{Content: strings.TrimRight(b.String(), "\n")}, nil
}
