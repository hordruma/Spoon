// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/orchestrator"
	"github.com/hordruma/spoon/internal/session"
)

// swarmProviderFor is the provider factory the swarm uses; a test seam so the
// swarm can run against a scripted provider without a real API key.
var swarmProviderFor = configuredProvider

type swarmOptions struct {
	provider    string
	model       string
	workspace   string
	maxTokens   int
	yes         bool
	concurrency int
	tasks       []string
	goal        string
	agents      int
	asJSON      bool
}

func newSwarmCmd() *cobra.Command {
	var opts swarmOptions
	cmd := &cobra.Command{
		Use:   "swarm",
		Short: "Fan a goal out to coordinated parallel sub-agents",
		Long: "Runs multiple sub-agents over the workspace, coordinated through a shared\n" +
			"blackboard, then synthesizes their results. Supply explicit --task flags, or\n" +
			"a --goal with --agents N to fan the goal into N angles.\n\n" +
			"Sub-agents share the workspace, so parallel file edits can conflict; the\n" +
			"default --concurrency is 1 (sequential coordination). Raise it deliberately.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSwarm(cmd, opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.provider, "provider", "deepseek", "model provider: deepseek, anthropic, openai, openrouter, ollama, or llama-server")
	f.StringVar(&opts.model, "model", "", "provider model identifier (required)")
	f.StringVarP(&opts.workspace, "workspace", "w", ".", "workspace directory exposed to tools")
	f.IntVar(&opts.maxTokens, "max-tokens", 0, "maximum model output tokens per turn (default 16384; 65536 for ollama and llama-server)")
	f.BoolVarP(&opts.yes, "yes", "y", false, "approve all high-risk and destructive gates")
	f.IntVar(&opts.concurrency, "concurrency", 1, "how many sub-agents run at once")
	f.StringArrayVar(&opts.tasks, "task", nil, "an explicit sub-agent task (repeatable)")
	f.StringVar(&opts.goal, "goal", "", "overall goal (fanned into --agents subtasks if no --task given)")
	f.IntVar(&opts.agents, "agents", 3, "number of sub-agents when fanning a --goal")
	f.BoolVar(&opts.asJSON, "json", false, "emit the swarm report as JSON")
	return cmd
}

func runSwarm(cmd *cobra.Command, opts swarmOptions) error {
	if strings.TrimSpace(opts.model) == "" {
		if fallback := defaultModelFor(opts.provider); fallback != "" {
			opts.model = fallback
			fmt.Fprintf(cmd.ErrOrStderr(), "spoon: no --model given, defaulting to %s\n", fallback)
		} else {
			return fmt.Errorf("--model is required for provider %s", opts.provider)
		}
	}
	specs, err := swarmSpecs(opts)
	if err != nil {
		return err
	}
	if err := loadDotEnv(filepath.Join(opts.workspace, ".env"), cmd.ErrOrStderr()); err != nil {
		return err
	}
	// Surface registry conflicts once for the whole swarm, same as `spoon run`.
	if reg, err := workspaceRegistry(opts.workspace); err == nil {
		warnToolConflicts(reg, cmd.ErrOrStderr())
	}

	bus := events.New(64)
	defer bus.Close()
	reader := bufio.NewReader(cmd.InOrStdin())
	// Confirmations are serialized on stderr/stdin; with parallel agents this is
	// only coherent under --yes, so parallel runs should pass --yes.
	var confirmMu = make(chan struct{}, 1)
	confirm := func(ctx context.Context, req engine.ConfirmRequest) (bool, error) {
		if opts.yes {
			return true, nil
		}
		confirmMu <- struct{}{}
		defer func() { <-confirmMu }()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Approve %s-risk %s?\n%s\nyes to continue: ", req.Risk, req.Action, req.Details)
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false, err
		}
		return strings.EqualFold(strings.TrimSpace(answer), "yes"), nil
	}

	runner := func(ctx context.Context, spec orchestrator.AgentSpec, bb *orchestrator.Blackboard) (orchestrator.AgentResult, error) {
		summary, err := runSwarmAgent(ctx, opts, spec, bus, confirm, bb)
		return orchestrator.AgentResult{Summary: summary}, err
	}
	report, runErr := orchestrator.RunSwarm(cmd.Context(), specs, runner, orchestrator.SwarmOptions{
		Concurrency: opts.concurrency,
		Synthesize:  swarmSynthesizer(opts),
	})
	if err := reportSwarm(cmd, report, opts.asJSON); err != nil {
		return err
	}
	return runErr // fail-loud: any sub-agent failure surfaces
}

// runSwarmAgent builds and runs one sub-agent engine loop, returning its final
// assistant text as the agent's summary.
func runSwarmAgent(ctx context.Context, opts swarmOptions, spec orchestrator.AgentSpec, bus *events.Bus, confirm engine.ConfirmFunc, bb *orchestrator.Blackboard) (string, error) {
	if opts.maxTokens <= 0 {
		opts.maxTokens = defaultMaxTokensFor(opts.provider)
	}
	p, err := swarmProviderFor(opts.provider)
	if err != nil {
		return "", err
	}
	reg, err := workspaceRegistry(opts.workspace)
	if err != nil {
		return "", err
	}
	reg.RegisterAdapter(riskGate{})
	eng := engine.New(p, reg, bus, engine.Options{Model: opts.model, MaxTokens: opts.maxTokens, Confirm: confirm})
	now := time.Now()
	sess := &engine.Session{
		System:  swarmSystemPrompt(spec),
		History: []engine.Message{{Role: engine.RoleUser, Text: spec.Task}},
		Ledger:  session.New("swarm-"+spec.ID+"-"+fmt.Sprint(now.UnixNano()), now),
	}
	runErr := eng.Run(ctx, sess)
	summary := lastAssistantText(sess)
	if summary != "" {
		bb.Post(spec.ID, summary)
	}
	return summary, runErr
}

// swarmSynthesizer folds the sub-agents' summaries into one report with a
// single tool-less provider call, so the "synthesized at the end" promise in
// the command help is kept by a real model pass, not string concatenation.
func swarmSynthesizer(opts swarmOptions) orchestrator.Synthesizer {
	return func(ctx context.Context, results []orchestrator.AgentResult, _ *orchestrator.Blackboard) (string, error) {
		p, err := swarmProviderFor(opts.provider)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		b.WriteString("Synthesize this multi-agent swarm's results into one report: what was accomplished, any conflicts or overlaps between agents, and the concrete next steps. Be concise.\n")
		for _, r := range orchestrator.SummariesByAgent(results) {
			status := "ok"
			if r.Failed {
				status = "FAILED"
			}
			fmt.Fprintf(&b, "\n[%s] agent %s:\n%s\n", status, r.ID, r.Summary)
		}
		resp, err := p.Generate(ctx, engine.Request{Model: opts.model, MaxTokens: opts.maxTokens, System: "You synthesize multi-agent coding results faithfully; never invent work that is not in the summaries.", Messages: []engine.Message{{Role: engine.RoleUser, Text: b.String()}}})
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(resp.Message.Text), nil
	}
}

func swarmSystemPrompt(spec orchestrator.AgentSpec) string {
	return fmt.Sprintf("You are sub-agent %s (%s) in a Spoon swarm. Work only through the provided tools, "+
		"preserve unrelated changes, focus on your assigned task, and end with a one-paragraph summary of what you did and found.",
		spec.ID, spec.Role)
}

func swarmSpecs(opts swarmOptions) ([]orchestrator.AgentSpec, error) {
	if len(opts.tasks) > 0 {
		return orchestrator.FanOutTasks(opts.tasks, "worker"), nil
	}
	if strings.TrimSpace(opts.goal) == "" {
		return nil, errors.New("provide --task (repeatable) or --goal with --agents")
	}
	if opts.agents < 1 {
		return nil, errors.New("--agents must be at least 1")
	}
	tasks := make([]string, opts.agents)
	for i := range tasks {
		tasks[i] = fmt.Sprintf("As sub-agent %d of %d, make focused progress on: %s", i+1, opts.agents, opts.goal)
	}
	return orchestrator.FanOutTasks(tasks, "worker"), nil
}

func lastAssistantText(sess *engine.Session) string {
	for i := len(sess.History) - 1; i >= 0; i-- {
		if sess.History[i].Role == engine.RoleAssistant && sess.History[i].Text != "" {
			return sess.History[i].Text
		}
	}
	return ""
}

func reportSwarm(cmd *cobra.Command, report orchestrator.SwarmReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	out := cmd.OutOrStdout()
	for _, r := range orchestrator.SummariesByAgent(report.Results) {
		status := "ok"
		if r.Failed {
			status = "FAILED"
		}
		if _, err := fmt.Fprintf(out, "[%s] %s: %s\n", status, r.ID, firstLineOf(r.Summary)); err != nil {
			return err
		}
	}
	if report.Synthesis != "" {
		if _, err := fmt.Fprintf(out, "\nSynthesis: %s\n", report.Synthesis); err != nil {
			return err
		}
	}
	return nil
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
