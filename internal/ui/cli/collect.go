// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/collectors"
	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func newCollectCmd() *cobra.Command {
	var dbPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "collect <profileID>",
		Short: "Derive passive-telemetry readings from observed behavior and store them",
		Long: "Reads the connector event log and Spoon's intervention log, derives\n" +
			"deployment-axis behavioral proxies (error monitoring, attention, inhibition),\n" +
			"and stores them as a passive_telemetry assessment. Per the provenance rule,\n" +
			"these outrank the gamified battery for deployment constructs but are still\n" +
			"outranked by clinical reports and manual overrides.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			profileID := args[0]
			s, err := openProfileStore(cmd, dbPath)
			if err != nil {
				return err
			}
			defer s.Close()
			if _, err := s.Profile(cmd.Context(), profileID); err != nil {
				return fmt.Errorf("profile %q: %w", profileID, err)
			}
			events, err := s.Events(cmd.Context(), 1000)
			if err != nil {
				return err
			}
			interventions, err := s.Interventions(cmd.Context(), profileID, 0)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			readings := collectors.PassiveReadings(events, interventions, now)
			if len(readings) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "not enough behavioral signal yet to derive passive readings")
				return err
			}
			assessment, stored := passiveAssessment(profileID, readings, now)
			if err := s.AddAssessment(cmd.Context(), assessment, stored); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(readings)
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out, "stored %d passive readings (passive_telemetry):\n", len(readings)); err != nil {
				return err
			}
			for _, r := range readings {
				if _, err := fmt.Fprintf(out, "  %-18s %.2f (deployment)\n", r.Dimension, r.Value); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dbPath, "db", "", "encrypted profile database path")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit the derived readings as JSON")
	return cmd
}

func passiveAssessment(profileID string, readings []scoring.Reading, at time.Time) (store.Assessment, []store.StoredReading) {
	a := store.Assessment{
		ID:         fmt.Sprintf("passive-%d", at.UnixNano()),
		ProfileID:  profileID,
		Instrument: "Passive telemetry",
		Source:     string(scoring.Passive),
		AssessedAt: at,
	}
	stored := make([]store.StoredReading, 0, len(readings))
	for i, r := range readings {
		stored = append(stored, store.StoredReading{
			ID:      fmt.Sprintf("%s-%d", a.ID, i+1),
			Reading: r,
		})
	}
	return a, stored
}
