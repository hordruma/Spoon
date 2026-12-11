// SPDX-License-Identifier: Apache-2.0
package desk

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/hordruma/spoon/internal/battery"
)

// batterySessionState is the Desk's single in-flight battery session plus the
// profile it will be persisted against on completion.
type batterySessionState struct {
	session   *battery.Session
	profileID string
}

// batterySeed produces the RNG seed for a new session. It is a package seam so
// tests can pin the stimulus sequence; production seeds from the wall clock.
var batterySeed = func() int64 { return time.Now().UnixNano() }

// BatteryPrompt is the JSON-friendly stimulus a renderer shows and times.
// The foreperiod has already elapsed server-side, so the renderer starts its
// latency clock the moment it paints the stimulus.
type BatteryPrompt struct {
	TaskName     string `json:"taskName"`
	Instructions string `json:"instructions"`
	Stimulus     string `json:"stimulus"`
	Kind         string `json:"kind"`
	Timed        bool   `json:"timed"`
	FirstOfTask  bool   `json:"firstOfTask"`
	ForeperiodMs int    `json:"foreperiodMs"`
}

// BatteryResult is one task's normalized capacity score for display.
type BatteryResult struct {
	TaskID     string  `json:"taskId"`
	Name       string  `json:"name"`
	Dimension  string  `json:"dimension"`
	Normalized float64 `json:"normalized"`
}

// BatteryStep is the result of advancing the session: the next prompt, or the
// finished battery's scores once Done is true.
type BatteryStep struct {
	Prompt       BatteryPrompt   `json:"prompt"`
	Done         bool            `json:"done"`
	AssessmentID string          `json:"assessmentId"`
	Results      []BatteryResult `json:"results"`
}

// BatteryStart creates a battery session for profileID and returns its first
// stimulus. Any session already in progress is canceled first so a fresh run
// never leaks the previous goroutine.
func (d *Desk) BatteryStart(profileID string) (BatteryPrompt, error) {
	if err := d.requireStore(); err != nil {
		return BatteryPrompt{}, err
	}
	if profileID == "" {
		return BatteryPrompt{}, fmt.Errorf("profile id is required")
	}
	if _, err := d.store.Profile(d.ctx, profileID); err != nil {
		return BatteryPrompt{}, fmt.Errorf("profile %q: %w", profileID, err)
	}
	if d.battery != nil && d.battery.session != nil {
		d.battery.session.Cancel()
	}
	rng := rand.New(rand.NewSource(batterySeed()))
	sess := battery.NewSession(rng, battery.Standard())
	prompt, err := sess.Start()
	if err != nil {
		return BatteryPrompt{}, err
	}
	d.battery = &batterySessionState{session: sess, profileID: profileID}
	return toBatteryPrompt(prompt), nil
}

// BatterySubmit records the participant's response to the current stimulus and
// returns the next step. On completion it persists the scored results as a
// gamified_battery assessment through the same store path the CLI uses.
func (d *Desk) BatterySubmit(text string, latencyMs int) (BatteryStep, error) {
	if d.battery == nil || d.battery.session == nil {
		return BatteryStep{}, fmt.Errorf("no battery session in progress")
	}
	latency := time.Duration(latencyMs) * time.Millisecond
	step, err := d.battery.session.Submit(text, latency)
	if err != nil {
		d.battery = nil
		return BatteryStep{}, err
	}
	if !step.Done {
		return BatteryStep{Prompt: toBatteryPrompt(step.Prompt)}, nil
	}
	profileID := d.battery.profileID
	d.battery = nil
	if err := d.requireStore(); err != nil {
		return BatteryStep{}, err
	}
	assessmentID := fmt.Sprintf("battery-%d", time.Now().UnixNano())
	now := time.Now().UTC()
	// One shared persistence path with the CLI: data-derived norms when the
	// profile has accumulated samples, and this run feeds the norm substrate.
	results, _, err := battery.PersistRun(d.ctx, d.store, profileID, assessmentID, step.Results, now)
	if err != nil {
		return BatteryStep{}, err
	}
	return BatteryStep{Done: true, AssessmentID: assessmentID, Results: toBatteryResults(results)}, nil
}

// BatteryCancel abandons any in-flight session. It is safe to call when no
// session is running, so a renderer can call it whenever the view is left.
func (d *Desk) BatteryCancel() error {
	if d.battery != nil && d.battery.session != nil {
		d.battery.session.Cancel()
	}
	d.battery = nil
	return nil
}

func toBatteryPrompt(p battery.Prompt) BatteryPrompt {
	return BatteryPrompt{
		TaskName:     p.TaskName,
		Instructions: p.Instructions,
		Stimulus:     p.Stimulus,
		Kind:         string(p.Kind),
		Timed:        p.Timed,
		FirstOfTask:  p.FirstOfTask,
		ForeperiodMs: int(p.Foreperiod / time.Millisecond),
	}
}

func toBatteryResults(results []battery.TaskResult) []BatteryResult {
	out := make([]BatteryResult, 0, len(results))
	for _, r := range results {
		out = append(out, BatteryResult{TaskID: r.TaskID, Name: r.Name, Dimension: r.Dimension, Normalized: r.Normalized})
	}
	return out
}
