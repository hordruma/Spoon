// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hordruma/spoon/internal/connectors"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/spf13/cobra"
)

func newConnectorCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "connector", Short: "Run Spoon as a hook or MCP sidecar for another agent"}
	cmd.AddCommand(newConnectorHookCmd(), newConnectorMCPCmd(), newConnectorStatusCmd(), newConnectorExampleCmd())
	return cmd
}
func newConnectorHookCmd() *cobra.Command {
	var host, dbPath string
	cmd := &cobra.Command{Use: "hook", Short: "Read one hook event as JSON from stdin and write the host response", RunE: func(cmd *cobra.Command, _ []string) error {
		event, err := connectors.DecodeHook(cmd.InOrStdin(), host)
		if err != nil {
			return err
		}
		if dbPath == "" {
			dbPath, err = defaultConnectorDBPath()
			if err != nil {
				return err
			}
		}
		s, err := store.Open(context.Background(), dbPath, profileKeyStore)
		if err != nil {
			return fmt.Errorf("open Spoon event store: %w", err)
		}
		defer s.Close()
		if _, err := connectors.PersistHook(context.Background(), s, event); err != nil {
			return fmt.Errorf("persist hook event: %w", err)
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(connectors.HookOutput(event, connectors.SupportContext(event)))
	}}
	cmd.Flags().StringVar(&host, "host", "auto", "auto, codex, claude-code, claude-flow, or generic")
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted Spoon profile database (defaults to the desktop database)")
	return cmd
}

func defaultConnectorDBPath() (string, error) {
	if configured := os.Getenv("SPOON_DB_PATH"); configured != "" {
		path, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("resolve SPOON_DB_PATH: %w", err)
		}
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "Spoon", "profile.db"), nil
}
func newConnectorMCPCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{Use: "mcp", Short: "Serve Spoon tools over MCP using JSON-RPC on stdio", RunE: func(cmd *cobra.Command, _ []string) error {
		var err error
		if dbPath == "" {
			dbPath, err = defaultConnectorDBPath()
			if err != nil {
				return err
			}
		}
		s, err := store.Open(context.Background(), dbPath, profileKeyStore)
		if err != nil {
			return fmt.Errorf("open Spoon event store: %w", err)
		}
		defer s.Close()
		return connectors.ServeMCPWithStore(cmd.InOrStdin(), cmd.OutOrStdout(), s)
	}}
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted Spoon profile database (defaults to the desktop database)")
	return cmd
}

func newConnectorStatusCmd() *cobra.Command {
	var dbPath string
	var limit int
	cmd := &cobra.Command{Use: "status", Short: "Show persisted connector events from the same store used by the desktop app", RunE: func(cmd *cobra.Command, _ []string) error {
		var err error
		if dbPath == "" {
			dbPath, err = defaultConnectorDBPath()
			if err != nil {
				return err
			}
		}
		s, err := store.Open(context.Background(), dbPath, profileKeyStore)
		if err != nil {
			return err
		}
		defer s.Close()
		events, err := s.Events(context.Background(), limit)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"database": s.Path(), "eventCount": len(events), "events": events})
	}}
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted Spoon profile database (defaults to the desktop database)")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum recent events")
	return cmd
}
func newConnectorExampleCmd() *cobra.Command {
	var host string
	cmd := &cobra.Command{Use: "example", Short: "Print a host configuration example", RunE: func(cmd *cobra.Command, _ []string) error {
		exe, _ := os.Executable()
		output, err := connectors.ExampleConfig(host, exe)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(output)
	}}
	cmd.Flags().StringVar(&host, "host", "", "configuration host: claude-code, claude-flow, codex, mcp, or generic")
	_ = cmd.MarkFlagRequired("host")
	return cmd
}
