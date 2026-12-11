// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/adapt"
	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func newAdaptCmd() *cobra.Command {
	var dbPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "adapt <profileID>",
		Short: "Show which profile-driven adapters are active and why",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			support, err := loadSupport(cmd, dbPath, args[0])
			if err != nil {
				return err
			}
			summary := support.Summary()
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(summary)
			}
			out := cmd.OutOrStdout()
			if len(summary) == 0 {
				_, err := fmt.Fprintln(out, "No adapters active: this profile is spared enough that Spoon stays out of the way.")
				return err
			}
			for _, s := range summary {
				if _, err := fmt.Fprintf(out, "%-18s need %.2f  (%s) — %s\n", s.Adapter, s.Need, s.Dimension, s.Effect); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted profile database path")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the active-adapter summary as JSON")
	return cmd
}

// loadReadings opens the profile store, confirms the profile exists, and returns
// its provenance-neutral readings.
func loadReadings(cmd *cobra.Command, dbPath, profileID string) ([]scoring.Reading, error) {
	s, err := openProfileStore(cmd, dbPath)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return storeReadings(cmd.Context(), s, profileID)
}

// storeReadings reads a profile's readings from an already-open store, verifying
// the profile exists first. Callers that keep the store open for the rest of a
// run (e.g. to record telemetry) use this instead of loadReadings.
func storeReadings(ctx context.Context, s *store.Store, profileID string) ([]scoring.Reading, error) {
	if _, err := s.Profile(ctx, profileID); err != nil {
		return nil, fmt.Errorf("profile %q: %w", profileID, err)
	}
	stored, err := s.Readings(ctx, profileID, "")
	if err != nil {
		return nil, err
	}
	readings := make([]scoring.Reading, 0, len(stored))
	for _, r := range stored {
		readings = append(readings, r.Reading)
	}
	return readings, nil
}

// loadSupport builds the deployment-axis support vector that drives adaptation.
func loadSupport(cmd *cobra.Command, dbPath, profileID string) (adapt.Support, error) {
	readings, err := loadReadings(cmd, dbPath, profileID)
	if err != nil {
		return adapt.Support{}, err
	}
	return adapt.FromReadings(readings), nil
}
