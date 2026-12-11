// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/router"
)

// parseCandidates turns "id=provider:model" specs (optionally with a price tail
// "@inUSD/outUSD" per Mtok) into router candidates. Example:
//
//	sonnet=anthropic:claude-sonnet-5@3/15
//	local=ollama:llama3
func parseCandidates(specs []string) ([]router.Candidate, error) {
	out := make([]router.Candidate, 0, len(specs))
	for _, spec := range specs {
		id, rest, ok := strings.Cut(spec, "=")
		if !ok || strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("candidate %q: want id=provider:model[@in/out]", spec)
		}
		var inPrice, outPrice float64
		if body, price, hasPrice := strings.Cut(rest, "@"); hasPrice {
			rest = body
			inStr, outStr, ok := strings.Cut(price, "/")
			if !ok {
				return nil, fmt.Errorf("candidate %q: price must be @in/out", spec)
			}
			var err error
			if inPrice, err = strconv.ParseFloat(inStr, 64); err != nil {
				return nil, fmt.Errorf("candidate %q: bad input price: %w", spec, err)
			}
			if outPrice, err = strconv.ParseFloat(outStr, 64); err != nil {
				return nil, fmt.Errorf("candidate %q: bad output price: %w", spec, err)
			}
		}
		provider, model, ok := strings.Cut(rest, ":")
		if !ok || strings.TrimSpace(provider) == "" || strings.TrimSpace(model) == "" {
			return nil, fmt.Errorf("candidate %q: want id=provider:model[@in/out]", spec)
		}
		out = append(out, router.Candidate{
			ID: strings.TrimSpace(id), Provider: strings.TrimSpace(provider), Model: strings.TrimSpace(model),
			InputPricePerMTok: inPrice, OutputPricePerMTok: outPrice,
		})
	}
	return out, nil
}

// routerStateStore adapts the profile store into router.Store, persisting the
// bandit snapshot as JSON under a scope key.
type routerStateStore struct {
	ctx   context.Context
	store *store.Store
	scope string
}

func (r routerStateStore) Load() (*router.Snapshot, error) {
	raw, err := r.store.RouterState(r.ctx, r.scope)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil // cold start
	}
	var snap router.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, fmt.Errorf("decode router state: %w", err)
	}
	return &snap, nil
}

func (r routerStateStore) Save(snap *router.Snapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("encode router state: %w", err)
	}
	return r.store.PutRouterState(r.ctx, r.scope, string(raw))
}
