// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hordruma/spoon/internal/battery"
)

func newBatteryCmd() *cobra.Command {
	var dbPath string
	cmd := &cobra.Command{Use: "battery", Short: "Run the quick-mode capacity battery"}
	cmd.PersistentFlags().StringVar(&dbPath, "db", "", "encrypted profile database path")
	cmd.AddCommand(newBatteryListCmd(), newBatteryRunCmd(&dbPath), newBatteryRecalibrateCmd(&dbPath))
	return cmd
}

func newBatteryRecalibrateCmd(dbPath *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "recalibrate <profileID>",
		Short: "Report accumulated battery-sample distributions (norm substrate)",
		Long: "Shows the observed distribution of each task's primary raw metric across\n" +
			"stored battery runs. This is the substrate for data-derived capacity norms;\n" +
			"the current scoring still uses the documented placeholder bounds until enough\n" +
			"samples accumulate to replace them soundly.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openProfileStore(cmd, *dbPath)
			if err != nil {
				return err
			}
			defer s.Close()
			if _, err := s.Profile(cmd.Context(), args[0]); err != nil {
				return fmt.Errorf("profile %q: %w", args[0], err)
			}
			out := cmd.OutOrStdout()
			defaults := battery.DefaultNorms()
			for _, task := range battery.Standard() {
				metric, _ := battery.PrimaryMetric(task.ID())
				samples, err := s.BatterySamples(cmd.Context(), args[0], task.ID(), metric)
				if err != nil {
					return err
				}
				values := make([]float64, len(samples))
				for i, sm := range samples {
					values[i] = sm.Value
				}
				lo, med, hi := distribution(values)
				def := defaults[task.ID()]
				spec, applied := battery.DeriveSpec(def, values, battery.DefaultMinSamples)
				status := fmt.Sprintf("default bounds %.1f→%.1f", def.Worst, def.Best)
				if applied {
					status = fmt.Sprintf("APPLIED derived bounds %.1f→%.1f", spec.Worst, spec.Best)
				}
				if _, err := fmt.Fprintf(out, "%-22s %-13s n=%d  min=%.1f median=%.1f max=%.1f  (%s)\n",
					task.ID(), metric, len(values), lo, med, hi, status); err != nil {
					return err
				}
			}
			return nil
		},
	}
	return cmd
}

// distribution returns min, median, max of values (zeros for an empty slice).
func distribution(values []float64) (lo, median, hi float64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	lo, hi = sorted[0], sorted[len(sorted)-1]
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		median = sorted[mid]
	} else {
		median = (sorted[mid-1] + sorted[mid]) / 2
	}
	return lo, median, hi
}

func newBatteryListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the battery's tasks and the capacity dimensions they measure",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			for _, task := range battery.Standard() {
				if _, err := fmt.Fprintf(out, "%-22s %-28s %s\n", task.ID(), task.Dimension(), task.Name()); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func newBatteryRunCmd(dbPath *string) *cobra.Command {
	var profileID, assessmentID string
	var seed int64
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Administer the battery and store capacity readings",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if profileID == "" || assessmentID == "" {
				return errors.New("--profile and --assessment are required")
			}
			s, err := openProfileStore(cmd, *dbPath)
			if err != nil {
				return err
			}
			defer s.Close()
			if _, err := s.Profile(cmd.Context(), profileID); err != nil {
				return fmt.Errorf("profile %q: %w", profileID, err)
			}

			if seed == 0 {
				seed = time.Now().UnixNano()
			}
			rng := rand.New(rand.NewSource(seed))
			// Interactive stimuli go to stderr so stdout carries only the
			// machine-readable result (JSON or summary).
			presenter := &terminalPresenter{out: cmd.ErrOrStderr(), reader: bufio.NewReader(cmd.InOrStdin())}
			results, err := battery.Run(presenter, rng, battery.Standard())
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			// Score against data-derived norms when enough PRIOR samples exist
			// (placeholder bounds otherwise) and feed the norm substrate — one
			// shared path with the desktop battery.
			results, derived, err := battery.PersistRun(cmd.Context(), s, profileID, assessmentID, results, now)
			if err != nil {
				return err
			}
			if len(derived) > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "spoon: data-derived norms applied for: %s\n", strings.Join(derived, ", "))
			}
			return reportBattery(cmd.OutOrStdout(), results, asJSON)
		},
	}
	cmd.Flags().StringVar(&profileID, "profile", "", "target profile id (required)")
	cmd.Flags().StringVar(&assessmentID, "assessment", "", "unique assessment id (required)")
	cmd.Flags().Int64Var(&seed, "seed", 0, "stimulus RNG seed (0 = time-based)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit results as JSON instead of a summary")
	return cmd
}

func reportBattery(out io.Writer, results []battery.TaskResult, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if _, err := fmt.Fprintf(out, "\nStored %d capacity readings (gamified_battery):\n", len(results)); err != nil {
		return err
	}
	for _, r := range results {
		if _, err := fmt.Fprintf(out, "  %-28s %.2f  (%s)\n", r.Dimension, r.Normalized, r.Name); err != nil {
			return err
		}
	}
	return nil
}

// terminalPresenter administers the battery over a text terminal. Its reaction-
// time latencies include terminal/stdin overhead and so are indicative rather
// than laboratory-grade; the GUI battery window implements the same Presenter
// with precise event timing (IMPLEMENTATION_PLAN M4/M7).
type terminalPresenter struct {
	out    io.Writer
	reader *bufio.Reader
}

func (t *terminalPresenter) Instruct(taskName, text string) {
	fmt.Fprintf(t.out, "\n== %s ==\n%s\n", taskName, text)
}

// batterySleep is the foreperiod delay, seamed so integration tests can disable
// real sleeping. Production uses time.Sleep.
var batterySleep = time.Sleep

func (t *terminalPresenter) Stimulus(prompt string, foreperiod time.Duration) (battery.Response, error) {
	if foreperiod > 0 {
		batterySleep(foreperiod)
	}
	if _, err := fmt.Fprintf(t.out, "%s\n> ", prompt); err != nil {
		return battery.Response{}, err
	}
	start := time.Now()
	line, err := t.reader.ReadString('\n')
	latency := time.Since(start)
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return battery.Response{}, err
	}
	return battery.Response{Text: strings.TrimSpace(line), Latency: latency}, nil
}
