// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hordruma/spoon/internal/engine"
)

// fakeSwarmProvider ends each sub-agent's turn immediately with a summary echoing
// its task, so the swarm can be exercised offline.
type fakeSwarmProvider struct{}

func (fakeSwarmProvider) Name() string { return "fake" }
func (fakeSwarmProvider) Generate(_ context.Context, req engine.Request) (*engine.Response, error) {
	task := ""
	for _, m := range req.Messages {
		if m.Role == engine.RoleUser {
			task = m.Text
		}
	}
	return &engine.Response{
		Message:    engine.Message{Role: engine.RoleAssistant, Text: "handled: " + task},
		StopReason: engine.StopEndTurn,
	}, nil
}
func (fakeSwarmProvider) Stream(context.Context, engine.Request) (<-chan engine.StreamChunk, error) {
	return nil, errors.New("not implemented")
}

func TestSwarmCommandFansOutAndSummarizes(t *testing.T) {
	old := swarmProviderFor
	swarmProviderFor = func(string) (engine.Provider, error) { return fakeSwarmProvider{}, nil }
	t.Cleanup(func() { swarmProviderFor = old })

	cmd := newSwarmCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--model", "m", "-w", t.TempDir(), "--task", "alpha", "--task", "beta", "--concurrency", "2", "--yes", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("swarm: %v", err)
	}
	var report struct {
		Results []struct {
			ID      string `json:"id"`
			Summary string `json:"summary"`
			Failed  bool   `json:"failed"`
		} `json:"results"`
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("parse report: %v\n%s", err, out.String())
	}
	if len(report.Results) != 2 {
		t.Fatalf("want 2 agents, got %d", len(report.Results))
	}
	if len(report.Findings) != 2 {
		t.Fatalf("want 2 blackboard findings, got %d", len(report.Findings))
	}
	for _, r := range report.Results {
		if r.Failed || !strings.Contains(r.Summary, "handled:") {
			t.Fatalf("unexpected agent result: %+v", r)
		}
	}
}

func TestSwarmRequiresTasksOrGoal(t *testing.T) {
	cmd := newSwarmCmd()
	cmd.SetArgs([]string{"--model", "m"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when neither --task nor --goal is given")
	}
}

// A refactor must not silently un-wire the synthesis pass the help text and
// README promise.
func TestSwarmSynthesizerIsWired(t *testing.T) {
	if swarmSynthesizer(swarmOptions{provider: "anthropic", model: "m"}) == nil {
		t.Fatal("swarmSynthesizer returned nil; runSwarm would ship without the promised synthesis")
	}
}
