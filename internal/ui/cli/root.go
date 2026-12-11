// SPDX-License-Identifier: Apache-2.0

// Package cli assembles Spoon's command-line surface (cobra). Command logic stays
// thin here; the real work lives in internal/engine and its subsystems so the GUI
// can drive the same core (IMPLEMENTATION_PLAN §3.8).
package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// version is set at build time via -ldflags "-X ...cli.version=...".
var version = "0.0.0-dev"

// NewRootCmd builds the root `spoon` command tree.
func NewRootCmd() *cobra.Command {
	var chatOpts chatOptions
	root := &cobra.Command{
		Use:           "spoon",
		Short:         "Spoon — a cognitive-profile-aware coding agent",
		Long:          "Spoon adapts a coding agent's behaviour to a user's cognitive profile:\nit gets out of the way of strong machinery and scaffolds real-world execution.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		// Bare `spoon` opens the interactive session; subcommands keep the
		// one-shot surfaces (run, swarm, profile, ...).
		RunE: func(cmd *cobra.Command, _ []string) error { return runChat(cmd, chatOpts) },
	}
	chatFlags(root, &chatOpts)
	root.AddCommand(newChatCmd())
	root.AddCommand(newVersionCmd())
	root.AddCommand(newRunCmd())
	root.AddCommand(newProfileCmd())
	root.AddCommand(newBatteryCmd())
	root.AddCommand(newAdaptCmd())
	root.AddCommand(newStatsCmd())
	root.AddCommand(newCollectCmd())
	root.AddCommand(newSwarmCmd())
	root.AddCommand(newConnectorCmd())
	root.AddCommand(newToolsCmd())
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the Spoon version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "spoon "+version)
			return err
		},
	}
}
