// SPDX-License-Identifier: Apache-2.0

// Command spoon-eval runs Spoon's evaluation harness (internal/eval) and writes a
// JSON report. It runs the offline, deterministic fixtures with a
// scripted provider — no API key, no network — which is what CI executes on every
// push/PR (IMPLEMENTATION_PLAN §3.9). It exits non-zero if any task fails so it
// can gate a pipeline.
//
// A future live mode (a real provider driving the same OfflineTasks) is intended
// to be added here behind a flag, guarded so it is skipped when no key is present.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/hordruma/spoon/internal/eval"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "spoon-eval:", err)
		os.Exit(1)
	}
}

func run(argv []string, stdout, stderr *os.File) error {
	fs := flag.NewFlagSet("spoon-eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "write the JSON report to this file instead of stdout")
	maxSteps := fs.Int("max-steps", 0, "cap provider round-trips per task (0 = engine default)")
	quiet := fs.Bool("quiet", false, "suppress the human-readable per-task summary on stderr")
	if err := fs.Parse(argv); err != nil {
		return err
	}

	runner := &eval.Runner{MaxSteps: *maxSteps}
	report := runner.RunAll(context.Background(), eval.OfflineScenarios())

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal report: %w", err)
	}
	if *out != "" {
		if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
			return fmt.Errorf("write report %s: %w", *out, err)
		}
	} else {
		if _, err := fmt.Fprintf(stdout, "%s\n", data); err != nil {
			return err
		}
	}

	if !*quiet {
		for _, res := range report.Results {
			status := "PASS"
			if !res.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(stderr, "[%s] %-14s %s\n", status, res.TaskID, res.Detail)
			if res.Error != "" {
				fmt.Fprintf(stderr, "         error: %s\n", res.Error)
			}
		}
		fmt.Fprintf(stderr, "score: %d/%d (%.0f%%)\n", report.Passed, report.Total, report.Score*100)
	}

	if report.Failed > 0 {
		return fmt.Errorf("%d of %d eval tasks failed", report.Failed, report.Total)
	}
	return nil
}
