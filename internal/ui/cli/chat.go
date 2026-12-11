// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/adapt"
	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/telemetry"
	"github.com/hordruma/spoon/internal/ui/tui"
)

// chatSystemPrompt is the interactive session's system prompt. The one-shot
// `spoon run` keeps its own; this one tells the model it is in a conversation.
const chatSystemPrompt = "You are Spoon, an interactive coding agent working in the user's terminal. Work only through the provided tools, preserve unrelated user changes, keep replies concise, and report failures plainly. The conversation continues across turns; do not repeat earlier work."

type chatOptions struct {
	provider  string
	model     string
	workspace string
	profile   string
	db        string
	yes       bool
	maxTokens int
	resume    string
}

// chatFlags registers the interactive session's flags on cmd; shared by the
// bare `spoon` root and the explicit `spoon chat`.
func chatFlags(cmd *cobra.Command, opts *chatOptions) {
	f := cmd.Flags()
	f.StringVar(&opts.provider, "provider", "deepseek", "model provider: deepseek, anthropic, openai, openrouter, ollama, or llama-server")
	f.StringVar(&opts.model, "model", "", "provider model identifier (defaults per provider)")
	f.StringVarP(&opts.workspace, "workspace", "w", ".", "workspace directory exposed to tools")
	f.StringVar(&opts.profile, "profile", "", "cognitive profile id whose adapters scaffold the session (default: SPOON_PROFILE or 'reference' when the profile exists)")
	f.StringVar(&opts.db, "db", "", "encrypted profile database path")
	f.BoolVarP(&opts.yes, "yes", "y", false, "approve all high-risk and destructive tool confirmation gates")
	f.IntVar(&opts.maxTokens, "max-tokens", 0, "maximum model output tokens per turn (default 16384; 65536 for ollama and llama-server)")
	f.StringVar(&opts.resume, "resume", "", "saved session id to continue (see /sessions)")
}

func newChatCmd() *cobra.Command {
	var opts chatOptions
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Open an interactive terminal session (the default when spoon runs with no arguments)",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runChat(cmd, opts) },
	}
	chatFlags(cmd, &opts)
	return cmd
}

func runChat(cmd *cobra.Command, opts chatOptions) error {
	workspace, err := filepath.Abs(opts.workspace)
	if err != nil {
		return err
	}
	if err := loadDotEnv(filepath.Join(workspace, ".env"), cmd.ErrOrStderr()); err != nil {
		return err
	}
	if strings.TrimSpace(opts.model) == "" {
		opts.model = defaultModelFor(opts.provider)
		if opts.model == "" {
			return fmt.Errorf("--model is required for provider %s", opts.provider)
		}
	}
	if opts.maxTokens <= 0 {
		opts.maxTokens = defaultMaxTokensFor(opts.provider)
	}
	provider, err := runProviderFor(opts.provider)
	if err != nil {
		return err
	}
	registry, err := workspaceRegistry(workspace)
	if err != nil {
		return err
	}
	warnToolConflicts(registry, cmd.ErrOrStderr())
	registry.RegisterAdapter(riskGate{})

	bus := events.New(256)
	defer bus.Close()

	// The store is always opened for the interactive session: it holds the
	// saved conversations as well as the profile. A missing default profile is
	// not an error; the session then runs unscaffolded.
	st, err := openProfileStore(cmd, opts.db)
	if err != nil {
		return err
	}
	defer st.Close()

	profileID := strings.TrimSpace(opts.profile)
	if profileID == "" {
		if id := defaultChatProfile(cmd.Context(), st); id != "" {
			profileID = id
		}
	}
	var adapters []string
	if profileID != "" {
		readings, err := storeReadings(cmd.Context(), st, profileID)
		if err != nil {
			return err
		}
		for _, a := range adapt.FromReadings(readings).Adapters() {
			registry.RegisterAdapter(a)
			adapters = append(adapters, a.Name())
		}
	}

	cfg := tui.Config{
		Provider: provider, ProviderName: opts.provider, Model: opts.model, MaxTokens: opts.maxTokens,
		ProviderFactory: runProviderFor, DefaultModelFor: defaultModelFor, DefaultTokens: defaultMaxTokensFor,
		Registry: registry, Bus: bus, Adapters: adapters,
		Store: st, ProfileID: profileID, Workspace: workspace,
		System: chatSystemPrompt, Version: version, AutoApprove: opts.yes,
	}
	if opts.resume != "" {
		hdr, ok, err := st.ChatSession(cmd.Context(), opts.resume)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("session %s not found", opts.resume)
		}
		msgs, err := st.ChatMessages(cmd.Context(), hdr.ID)
		if err != nil {
			return err
		}
		for _, cm := range msgs {
			var em engine.Message
			if json.Unmarshal(cm.Payload, &em) == nil {
				cfg.History = append(cfg.History, em)
			}
		}
		cfg.SessionID, cfg.Title = hdr.ID, hdr.Title
		if hdr.ProfileID != "" {
			cfg.ProfileID = hdr.ProfileID
		}
	}

	// Telemetry keyed by the chat session so `spoon stats` sees interactive
	// adaptation the same way it sees one-shot runs.
	if profileID != "" {
		rec := telemetry.New(st, profileID, chatSessionID(cfg))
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
	return tui.Run(cmd.Context(), cfg)
}

func chatSessionID(cfg tui.Config) string {
	if cfg.SessionID != "" {
		return cfg.SessionID
	}
	return "chat"
}

// defaultChatProfile picks the profile an interactive session scaffolds with
// when --profile is not given: SPOON_PROFILE, else "reference", but only when
// that profile actually exists so a fresh install runs unscaffolded rather than
// failing.
func defaultChatProfile(ctx context.Context, st *store.Store) string {
	id := strings.TrimSpace(envProfile())
	if id == "" {
		id = "reference"
	}
	if _, err := st.Profile(ctx, id); err != nil {
		return ""
	}
	return id
}

func envProfile() string { return os.Getenv("SPOON_PROFILE") }
