// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/hordruma/spoon/internal/engine"
	fstool "github.com/hordruma/spoon/internal/tools/fs"
	gittool "github.com/hordruma/spoon/internal/tools/git"
	searchtool "github.com/hordruma/spoon/internal/tools/search"
	shelltool "github.com/hordruma/spoon/internal/tools/shell"
	testtool "github.com/hordruma/spoon/internal/tools/test"
	"github.com/spf13/cobra"
)

// workspaceRegistry builds the tool registry every agent surface shares: the
// built-in workspace tools as the core tier. Additional tools register through
// engine.RegisterDeferredTool and resolve on demand via find_tool.
func workspaceRegistry(workspace string) (*engine.Registry, error) {
	fs, err := fstool.New(workspace)
	if err != nil {
		return nil, err
	}
	shell, err := shelltool.New(workspace)
	if err != nil {
		return nil, err
	}
	tests, err := testtool.New(workspace)
	if err != nil {
		return nil, err
	}
	search, err := searchtool.New(workspace)
	if err != nil {
		return nil, err
	}
	registry := engine.NewRegistry()
	for _, tool := range []engine.Tool{fs, gittool.New(workspace), search, shell, tests} {
		if err := registry.RegisterTool(tool); err != nil {
			return nil, err
		}
	}
	// The finder only earns its schema cost once a deferred tier exists.
	if len(registry.DeferredSpecs()) > 0 {
		if err := registry.RegisterTool(registry.FinderTool()); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// warnToolConflicts surfaces registry conflicts without blocking the run: a
// conflict is a wiring smell the person should see, not a reason to refuse
// work that may not touch the overlapping tools.
func warnToolConflicts(registry *engine.Registry, w io.Writer) {
	for _, c := range registry.Conflicts() {
		fmt.Fprintf(w, "spoon: tool conflict (%s): %s and %s — %s\n", c.Kind, c.Tools[0], c.Tools[1], c.Detail)
	}
}

func newToolsCmd() *cobra.Command {
	var workspace string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "List the agent's tool registry and any conflicts",
		Long: `List every registered tool: the always-active core tier, any deferred
tools awaiting resolution, and conflicts between tools claiming the same name
or capability.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			registry, err := workspaceRegistry(workspace)
			if err != nil {
				return err
			}
			active, deferred, conflicts := registry.ToolSpecs(), registry.DeferredSpecs(), registry.Conflicts()
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{
					"active": active, "deferred": deferred, "conflicts": conflicts,
				})
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "ACTIVE (%d) — schemas sent to the model every step\n", len(active))
			for _, spec := range active {
				fmt.Fprintf(out, "  %-10s %s\n", spec.Name, spec.Description)
			}
			fmt.Fprintf(out, "DEFERRED (%d) — resolved on demand via find_tool or direct call\n", len(deferred))
			for _, spec := range deferred {
				fmt.Fprintf(out, "  %-10s %s\n", spec.Name, spec.Description)
			}
			if len(conflicts) == 0 {
				fmt.Fprintln(out, "CONFLICTS: none")
				return nil
			}
			fmt.Fprintf(out, "CONFLICTS (%d)\n", len(conflicts))
			for _, c := range conflicts {
				fmt.Fprintf(out, "  %-16s %s / %s — %s\n", c.Kind, c.Tools[0], c.Tools[1], c.Detail)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&workspace, "workspace", "w", ".", "workspace directory exposed to tools")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the registry as JSON")
	return cmd
}
