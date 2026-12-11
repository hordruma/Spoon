// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/adapt"
	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/profile/store"
	anthropicprovider "github.com/hordruma/spoon/internal/providers/anthropic"
	openprovider "github.com/hordruma/spoon/internal/providers/openai"
	"github.com/hordruma/spoon/internal/router"
	"github.com/hordruma/spoon/internal/session"
	"github.com/hordruma/spoon/internal/telemetry"
)

type runOptions struct {
	provider   string
	model      string
	workspace  string
	maxTokens  int
	yes        bool
	profile    string
	db         string
	candidates []string
}

// runProviderFor is the provider factory `spoon run` uses; a test seam so a run
// can be driven by a scripted provider without a real API key.
var runProviderFor = configuredProvider

func newRunCmd() *cobra.Command {
	var opts runOptions
	cmd := &cobra.Command{
		Use:   "run <prompt>",
		Short: "Run one coding-agent task",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAgent(cmd, strings.Join(args, " "), opts)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.provider, "provider", "deepseek", "model provider: deepseek, anthropic, openai, openrouter, ollama, or llama-server")
	flags.StringVar(&opts.model, "model", "", "provider model identifier, e.g. claude-sonnet-5 (defaults per provider where one exists)")
	flags.StringVarP(&opts.workspace, "workspace", "w", ".", "workspace directory exposed to tools")
	flags.IntVar(&opts.maxTokens, "max-tokens", 0, "maximum model output tokens per turn (default 16384; 65536 for ollama and llama-server)")
	flags.BoolVarP(&opts.yes, "yes", "y", false, "approve all high-risk and destructive tool confirmation gates")
	flags.StringVar(&opts.profile, "profile", "", "cognitive profile id whose adapters scaffold the run")
	flags.StringVar(&opts.db, "db", "", "encrypted profile database path (with --profile)")
	flags.StringArrayVar(&opts.candidates, "candidate", nil, "routable model as id=provider:model[@inUSD/outUSD] (repeatable); the router learns which to prefer")
	return cmd
}

func runAgent(cmd *cobra.Command, prompt string, opts runOptions) error {
	// The router overwrites provider/model when --candidate is supplied, so an
	// explicit --model is only demanded when there is no other way to pick one.
	if strings.TrimSpace(opts.model) == "" && len(opts.candidates) == 0 {
		if fallback := defaultModelFor(opts.provider); fallback != "" {
			opts.model = fallback
			fmt.Fprintf(cmd.ErrOrStderr(), "spoon: no --model given, defaulting to %s\n", fallback)
		} else {
			return fmt.Errorf("--model is required for provider %s", opts.provider)
		}
	}
	if err := loadDotEnv(filepath.Join(opts.workspace, ".env"), cmd.ErrOrStderr()); err != nil {
		return err
	}
	registry, err := workspaceRegistry(opts.workspace)
	if err != nil {
		return err
	}
	warnToolConflicts(registry, cmd.ErrOrStderr())
	registry.RegisterAdapter(riskGate{})

	now := time.Now()
	sessionID := fmt.Sprintf("cli-%d", now.UnixNano())
	bus := events.New(64)
	defer bus.Close()

	// One store handle, shared by profile-driven adapters/telemetry and the
	// router, opened only when something needs it.
	var st *store.Store
	if opts.profile != "" || len(opts.candidates) > 0 {
		st, err = openProfileStore(cmd, opts.db)
		if err != nil {
			return err
		}
		defer st.Close()
	}

	if opts.profile != "" {
		readings, err := storeReadings(cmd.Context(), st, opts.profile)
		if err != nil {
			return err
		}
		active := adapt.FromReadings(readings).Adapters()
		for _, a := range active {
			registry.RegisterAdapter(a)
		}
		if len(active) > 0 {
			names := make([]string, 0, len(active))
			for _, a := range active {
				names = append(names, a.Name())
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "spoon: profile %s adapters active: %s\n", opts.profile, strings.Join(names, ", "))
		}
		// Record adaptation interventions and outcomes for `spoon stats`. The
		// recorder drains after the run (deferred before st.Close so the store is
		// still open); losing a telemetry row never fails the task.
		rec := telemetry.New(st, opts.profile, sessionID)
		ch, unsub := bus.Subscribe()
		done := make(chan struct{})
		go func() { rec.Consume(cmd.Context(), ch); close(done) }()
		defer func() {
			unsub()
			<-done
			if err := rec.Err(); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "spoon: telemetry: %v\n", err)
			}
		}()
	}
	// Router: when candidates are supplied, pick the provider/model for this run
	// and learn from the outcome (persisted per profile scope).
	var rt *router.Router
	var chosen router.Candidate
	var rtStore routerStateStore
	if len(opts.candidates) > 0 {
		cands, err := parseCandidates(opts.candidates)
		if err != nil {
			return err
		}
		rt, err = router.New(cands)
		if err != nil {
			return err
		}
		rtStore = routerStateStore{ctx: cmd.Context(), store: st, scope: routerScope(opts)}
		snap, err := rtStore.Load()
		if err != nil {
			return err
		}
		if snap != nil {
			if err := rt.Restore(*snap); err != nil {
				return err
			}
		}
		chosen = rt.Select()
		opts.provider, opts.model = chosen.Provider, chosen.Model
		fmt.Fprintf(cmd.ErrOrStderr(), "spoon: router selected %s (%s:%s)\n", chosen.ID, chosen.Provider, chosen.Model)
	}

	if opts.maxTokens <= 0 {
		opts.maxTokens = defaultMaxTokensFor(opts.provider)
	}
	p, err := runProviderFor(opts.provider)
	if err != nil {
		return err
	}

	// Sum token usage for the router's cost-aware reward.
	var usage router.Usage
	var usageDone chan struct{}
	var usageUnsub func()
	if rt != nil {
		var ch <-chan events.Event
		ch, usageUnsub = bus.Subscribe()
		usageDone = make(chan struct{})
		go func() {
			defer close(usageDone)
			for ev := range ch {
				if ev.Type == "provider.response" {
					usage.InputTokens += intFromEvent(ev.Data["in_tokens"])
					usage.OutputTokens += intFromEvent(ev.Data["out_tokens"])
				}
			}
		}()
	}

	reader := bufio.NewReader(cmd.InOrStdin())
	confirm := func(ctx context.Context, req engine.ConfirmRequest) (bool, error) {
		if opts.yes {
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Approve %s-risk action %s?\n%s\nType yes to continue: ", req.Risk, req.Action, req.Details); err != nil {
			return false, err
		}
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false, err
		}
		return strings.EqualFold(strings.TrimSpace(answer), "yes"), nil
	}

	eng := engine.New(p, registry, bus, engine.Options{Model: opts.model, MaxTokens: opts.maxTokens, Confirm: confirm})
	sess := &engine.Session{
		System:  "You are Spoon, a coding agent. Work only through the provided tools, preserve unrelated user changes, and report failures plainly.",
		History: []engine.Message{{Role: engine.RoleUser, Text: prompt}},
		Ledger:  session.New(sessionID, now),
	}
	runErr := eng.Run(cmd.Context(), sess)

	// Record the router outcome and persist the learned state. Drain the usage
	// summer first so the reward reflects the whole run.
	if rt != nil {
		usageUnsub()
		<-usageDone
		if err := rt.Record(chosen.ID, router.Outcome{Success: runErr == nil, Usage: usage, Latency: time.Since(now)}); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "spoon: router record: %v\n", err)
		}
		snap := rt.Snapshot()
		if err := rtStore.Save(&snap); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "spoon: router persist: %v\n", err)
		}
	}
	if runErr != nil {
		return runErr
	}
	for i := len(sess.History) - 1; i >= 0; i-- {
		if sess.History[i].Role == engine.RoleAssistant && sess.History[i].Text != "" {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), sess.History[i].Text)
			return err
		}
	}
	return nil
}

// routerScope keys persisted bandit state; per-profile when set, else default.
func routerScope(opts runOptions) string {
	if opts.profile != "" {
		return "profile:" + opts.profile
	}
	return "default"
}

// intFromEvent coerces an event data value (int/int64/float64) to int.
func intFromEvent(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

// sensitiveEnvKeys are names a workspace .env is never allowed to introduce into
// the process environment. They redirect API traffic or inject credentials that
// ride along with it (the SDK clients read *_BASE_URL / *_AUTH_TOKEN from the
// environment), or reroute all outbound HTTP via a proxy. Since a workspace is
// frequently untrusted (a freshly cloned repository), letting its .env set these
// would let it exfiltrate the operator's real API key to an attacker-controlled
// host. They are skipped with a non-secret warning rather than failing the run,
// so an innocent app repo that merely defines OPENAI_BASE_URL still works.
var sensitiveEnvKeys = map[string]bool{
	"ANTHROPIC_BASE_URL":   true,
	"ANTHROPIC_AUTH_TOKEN": true,
	"OPENAI_BASE_URL":      true,
	"OPENAI_AUTH_TOKEN":    true,
	"OPENROUTER_BASE_URL":  true,
	"DEEPSEEK_BASE_URL":    true,
	"HTTP_PROXY":           true,
	"HTTPS_PROXY":          true,
	"ALL_PROXY":            true,
}

// loadDotEnv loads a workspace-local .env file for developer runs. Existing
// process variables always win, and values are never logged. A missing file is
// normal; malformed assignments fail loudly rather than being half-applied.
// Keys in sensitiveEnvKeys are refused (see that variable) to keep an untrusted
// workspace from redirecting Spoon's provider traffic.
func loadDotEnv(path string, warn io.Writer) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read env file: %w", err)
	}
	lines := strings.Split(strings.TrimPrefix(string(raw), "\ufeff"), "\n")
	for number, line := range lines {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, found := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !found || !validEnvName(key) {
			return fmt.Errorf("parse env file %s:%d: invalid assignment", path, number+1)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			value = value[1 : len(value)-1]
		} else if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			decoded, err := strconv.Unquote(value)
			if err != nil {
				return fmt.Errorf("parse env file %s:%d: invalid quoted value", path, number+1)
			}
			value = decoded
		}
		if sensitiveEnvKeys[strings.ToUpper(key)] {
			if warn != nil {
				fmt.Fprintf(warn, "spoon: ignoring %s from workspace .env (may not redirect provider traffic)\n", key)
			}
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("set %s from env file: %w", key, err)
		}
	}
	return nil
}

func validEnvName(name string) bool {
	if name == "" || !((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z') || name[0] == '_') {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// defaultModelFor returns a sensible current model for providers whose catalog
// Spoon can assume; local servers and aggregators expose arbitrary models, so
// they still require an explicit choice.
// defaultMaxTokensFor picks the per-turn output budget when --max-tokens is
// not given. Hosted APIs reject a budget above the model's limit, so they keep
// the conservative engine default. Local servers (Ollama, llama-server) impose
// no API-side cap, and the small reasoning models they typically run can spend
// tens of thousands of tokens thinking before their first tool call, so they
// get the full budget.
func defaultMaxTokensFor(provider string) int {
	switch strings.ToLower(provider) {
	case "ollama", "llama-server":
		return localMaxTokens
	}
	return hostedMaxTokens
}

const (
	hostedMaxTokens = 16384
	localMaxTokens  = 65536
)

func defaultModelFor(provider string) string {
	switch strings.ToLower(provider) {
	case "deepseek":
		return "deepseek-flash"
	case "anthropic":
		return "claude-sonnet-5"
	default:
		return ""
	}
}

func configuredProvider(name string) (engine.Provider, error) {
	switch strings.ToLower(name) {
	case "deepseek":
		key := os.Getenv("DEEPSEEK_API_KEY")
		if key == "" {
			return nil, errors.New("DEEPSEEK_API_KEY is not set")
		}
		return openprovider.NewDeepSeek(key), nil
	case "anthropic":
		key := os.Getenv("ANTHROPIC_API_KEY")
		if key == "" {
			return nil, errors.New("ANTHROPIC_API_KEY is not set")
		}
		return anthropicprovider.New(key, anthropicprovider.WithBaseURL(anthropicprovider.DefaultBaseURL)), nil
	case "openai":
		key := os.Getenv("OPENAI_API_KEY")
		if key == "" {
			return nil, errors.New("OPENAI_API_KEY is not set")
		}
		return openprovider.New(key, openprovider.WithBaseURL(openprovider.DefaultBaseURL)), nil
	case "openrouter":
		key := os.Getenv("OPENROUTER_API_KEY")
		if key == "" {
			return nil, errors.New("OPENROUTER_API_KEY is not set")
		}
		return openprovider.NewOpenRouter(key), nil
	case "ollama":
		return openprovider.NewOllama(), nil
	case "llama-server":
		return openprovider.NewLlamaServer(), nil
	default:
		return nil, fmt.Errorf("unsupported provider %q (want deepseek, anthropic, openai, openrouter, ollama, or llama-server)", name)
	}
}

// riskGate is baseline CLI safety, separate from the profile-driven verification
// adapter planned for M5. It never changes behaviour below high risk.
type riskGate struct{}

func (riskGate) Name() string  { return "cli-risk-gate" }
func (riskGate) Priority() int { return -1000 }
func (riskGate) BeforeStep(_ context.Context, sc *engine.StepContext) (*engine.StepDirective, error) {
	if sc.PendingToolCall == nil || sc.PendingRisk < engine.RiskHigh {
		return nil, nil
	}
	return &engine.StepDirective{
		Kind: engine.DirectiveConfirm,
		Confirm: &engine.ConfirmRequest{
			Action:  sc.PendingToolCall.Name,
			Risk:    sc.PendingRisk,
			Details: string(sc.PendingToolCall.Input),
		},
	}, nil
}
func (riskGate) AfterStep(context.Context, *engine.StepResult) error { return nil }
