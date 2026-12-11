// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
	"github.com/hordruma/spoon/internal/profile/store"
)

func TestBatteryListShowsTasks(t *testing.T) {
	cmd := newBatteryListCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"simple_rt", "choice_rt", "digit_span_forward", "digit_span_backward", "working_memory"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("battery list missing %q:\n%s", want, out.String())
		}
	}
}

func TestBatteryRunPersistsCapacityReadings(t *testing.T) {
	old := profileKeyStore
	profileKeyStore = &cliMemoryKeys{values: map[string]string{}}
	t.Cleanup(func() { profileKeyStore = old })
	oldSleep := batterySleep
	batterySleep = func(time.Duration) {}
	t.Cleanup(func() { batterySleep = oldSleep })

	db := filepath.Join(t.TempDir(), "profile.db")

	// Create the profile first.
	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatalf("create profile: %v", err)
	}

	// Run the battery. Answers are supplied via stdin; content need not be
	// correct — the run must complete and persist four capacity readings.
	run := newBatteryRunCmd(&db)
	var out bytes.Buffer
	run.SetOut(&out)
	run.SetIn(strings.NewReader(strings.Repeat("l\n", 40)))
	run.SetArgs([]string{"--profile", "reference", "--assessment", "battery-1", "--seed", "42", "--json"})
	if err := run.Execute(); err != nil {
		t.Fatalf("battery run: %v", err)
	}
	var results []map[string]any
	if err := json.Unmarshal(out.Bytes(), &results); err != nil {
		t.Fatalf("parse results: %v\n%s", err, out.String())
	}
	if len(results) != 4 {
		t.Fatalf("want 4 task results, got %d", len(results))
	}

	// Verify the readings landed and are capacity/gamified_battery.
	show := newProfileShowCmd(&db)
	var showOut bytes.Buffer
	show.SetOut(&showOut)
	show.SetArgs([]string{"reference"})
	if err := show.Execute(); err != nil {
		t.Fatalf("profile show: %v", err)
	}
	if !strings.Contains(showOut.String(), string(scoring.Battery)) {
		t.Fatalf("profile show did not surface battery readings:\n%s", showOut.String())
	}
	if !strings.Contains(showOut.String(), "working_memory") {
		t.Fatalf("expected working_memory dimension:\n%s", showOut.String())
	}
}

func TestBatteryRecalibrateReportsSamples(t *testing.T) {
	keys := &cliMemoryKeys{values: map[string]string{}}
	old := profileKeyStore
	profileKeyStore = keys
	t.Cleanup(func() { profileKeyStore = old })

	db := filepath.Join(t.TempDir(), "profile.db")
	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	s, err := store.Open(ctx, db, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []float64{240, 300, 270} {
		if err := s.AddBatterySample(ctx, store.BatterySample{
			ProfileID: "reference", TaskID: "simple_rt", Metric: "median_rt_ms", Value: v,
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	cmd := newBatteryRecalibrateCmd(&db)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"reference"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("recalibrate: %v", err)
	}
	if !strings.Contains(out.String(), "simple_rt") || !strings.Contains(out.String(), "n=3") {
		t.Fatalf("recalibrate report missing simple_rt n=3:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "median=270") {
		t.Fatalf("expected median=270 in report:\n%s", out.String())
	}
}

func TestBatteryRecalibrateAppliesDerivedNormsAtThreshold(t *testing.T) {
	keys := &cliMemoryKeys{values: map[string]string{}}
	old := profileKeyStore
	profileKeyStore = keys
	t.Cleanup(func() { profileKeyStore = old })

	db := filepath.Join(t.TempDir(), "profile.db")
	create := newProfileCreateCmd(&db)
	create.SetArgs([]string{"reference", "--name", "Reference"})
	if err := create.Execute(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := store.Open(ctx, db, keys)
	if err != nil {
		t.Fatal(err)
	}
	// 10 forward-span samples (>= DefaultMinSamples) → derived bounds applied.
	for _, v := range []float64{3, 4, 4, 5, 5, 6, 6, 7, 7, 8} {
		if err := s.AddBatterySample(ctx, store.BatterySample{
			ProfileID: "reference", TaskID: "digit_span_forward", Metric: "max_span", Value: v,
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	cmd := newBatteryRecalibrateCmd(&db)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"reference"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "digit_span_forward") || !strings.Contains(out.String(), "APPLIED derived bounds") {
		t.Fatalf("expected derived bounds applied for digit_span_forward:\n%s", out.String())
	}
}
