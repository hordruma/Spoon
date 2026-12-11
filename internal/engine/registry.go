// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Registry holds the tools and adapters available to an engine. It is plugin-
// style (IMPLEMENTATION_PLAN §3.1): subsystems register their tools/adapters at
// startup, the loop looks tools up by name and iterates adapters in priority
// order. Safe for concurrent use.
//
// Tools register in one of two tiers. Core tools are always exposed to the
// model. Deferred tools are registered but their schemas stay out of the
// request until resolved — by a find_tool query or by the model calling them
// directly — so the registry can hold arbitrarily many tools without paying
// for every schema on every step.
type Registry struct {
	mu       sync.RWMutex
	tools    map[string]*registeredTool
	adapters []Adapter
	sorted   bool // adapters currently sorted by Priority
}

type registeredTool struct {
	tool     Tool
	deferred bool // registered into the deferred tier
	active   bool // deferred tool resolved into the active set
}

// Keyworder is an optional Tool extension: explicit capability keywords used
// for deferred-tool resolution and for conflict detection between tools that
// claim the same capability.
type Keyworder interface{ Keywords() []string }

// Conflict describes a detected overlap between two registered tools. The
// registry never resolves a conflict silently; it reports so the operator (or
// the CLI at startup) can surface it.
type Conflict struct {
	Kind   string // "name-case" or "keyword-overlap"
	Tools  [2]string
	Detail string
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]*registeredTool)}
}

// RegisterTool adds an always-exposed core tool. It errors on a duplicate name
// so wiring mistakes fail loud at startup rather than silently shadowing a tool.
func (r *Registry) RegisterTool(t Tool) error { return r.register(t, false) }

// RegisterDeferredTool adds a tool whose schema stays out of provider requests
// until it is resolved. Same duplicate-name discipline as RegisterTool.
func (r *Registry) RegisterDeferredTool(t Tool) error { return r.register(t, true) }

func (r *Registry) register(t Tool, deferred bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := t.Name()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("engine: tool %q already registered", name)
	}
	r.tools[name] = &registeredTool{tool: t, deferred: deferred, active: !deferred}
	return nil
}

// Tool looks up a registered tool by name, in either tier.
func (r *Registry) Tool(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.tools[name]
	if !ok {
		return nil, false
	}
	return entry.tool, true
}

// Resolve looks up a tool and activates it if it was deferred. The second
// return reports whether this call performed the activation, so the loop can
// record the resolution.
func (r *Registry) Resolve(name string) (tool Tool, activated, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, exists := r.tools[name]
	if !exists {
		return nil, false, false
	}
	if entry.deferred && !entry.active {
		entry.active = true
		activated = true
	}
	return entry.tool, activated, true
}

// ToolSpecs returns the schema-only specs for the active set — core tools plus
// any resolved deferred tools — for handing to a Provider. Order is stable (by
// name) for deterministic requests.
func (r *Registry) ToolSpecs() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]ToolSpec, 0, len(r.tools))
	for _, entry := range r.tools {
		if entry.active {
			specs = append(specs, SpecOf(entry.tool))
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// DeferredSpecs returns the specs of registered-but-unresolved tools, for
// inspection surfaces like `spoon tools`.
func (r *Registry) DeferredSpecs() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	specs := make([]ToolSpec, 0)
	for _, entry := range r.tools {
		if !entry.active {
			specs = append(specs, SpecOf(entry.tool))
		}
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// FindTools scores registered tools against a free-text query and activates
// the matches, returning their specs (best first). Matching is deliberately
// simple and inspectable: token hits in the name weigh most, declared
// keywords next, description text least.
func (r *Registry) FindTools(query string, max int) []ToolSpec {
	if max <= 0 {
		max = 5
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return nil
	}
	type scored struct {
		entry *registeredTool
		score int
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	matches := make([]scored, 0)
	for _, entry := range r.tools {
		score := 0
		name := strings.ToLower(entry.tool.Name())
		desc := strings.ToLower(entry.tool.Description())
		keywords := toolKeywords(entry.tool)
		for _, token := range tokens {
			if strings.Contains(name, token) {
				score += 3
			}
			for _, keyword := range keywords {
				if strings.Contains(keyword, token) {
					score += 2
					break
				}
			}
			if strings.Contains(desc, token) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, scored{entry, score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].entry.tool.Name() < matches[j].entry.tool.Name()
	})
	if len(matches) > max {
		matches = matches[:max]
	}
	specs := make([]ToolSpec, 0, len(matches))
	for _, m := range matches {
		m.entry.active = true
		specs = append(specs, SpecOf(m.entry.tool))
	}
	return specs
}

// Conflicts reports overlaps across every registered tool, active or deferred.
// Exact duplicate names are impossible (registration fails loud); what remains
// detectable is a case-only name difference and two tools claiming the same
// declared capability keyword.
func (r *Registry) Conflicts() []Conflict {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Conflict, 0)
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			a, b := r.tools[names[i]].tool, r.tools[names[j]].tool
			if strings.EqualFold(names[i], names[j]) {
				out = append(out, Conflict{Kind: "name-case", Tools: [2]string{names[i], names[j]}, Detail: "names differ only by case; providers may treat them as one tool"})
			}
			if shared := sharedKeywords(a, b); len(shared) > 0 {
				out = append(out, Conflict{Kind: "keyword-overlap", Tools: [2]string{names[i], names[j]}, Detail: "both claim: " + strings.Join(shared, ", ")})
			}
		}
	}
	return out
}

func toolKeywords(t Tool) []string {
	k, ok := t.(Keyworder)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(k.Keywords()))
	for _, keyword := range k.Keywords() {
		keyword = strings.ToLower(strings.TrimSpace(keyword))
		if keyword != "" {
			out = append(out, keyword)
		}
	}
	return out
}

func sharedKeywords(a, b Tool) []string {
	ka, kb := toolKeywords(a), toolKeywords(b)
	if len(ka) == 0 || len(kb) == 0 {
		return nil
	}
	set := make(map[string]bool, len(ka))
	for _, k := range ka {
		set[k] = true
	}
	shared := make([]string, 0)
	for _, k := range kb {
		if set[k] {
			shared = append(shared, k)
		}
	}
	sort.Strings(shared)
	return shared
}

// RegisterAdapter adds an adapter. Adapters are ordered by Priority when iterated.
func (r *Registry) RegisterAdapter(a Adapter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters = append(r.adapters, a)
	r.sorted = false
}

// Adapters returns the registered adapters in ascending Priority order (lower =
// earlier). The returned slice is a copy; callers may iterate freely.
func (r *Registry) Adapters() []Adapter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sorted {
		sort.SliceStable(r.adapters, func(i, j int) bool {
			return r.adapters[i].Priority() < r.adapters[j].Priority()
		})
		r.sorted = true
	}
	out := make([]Adapter, len(r.adapters))
	copy(out, r.adapters)
	return out
}
