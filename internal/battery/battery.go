// SPDX-License-Identifier: Apache-2.0

// Package battery implements Spoon's quick-mode cognitive battery (M4).
//
// The battery measures raw-capacity constructs only — reaction time, processing
// speed, and working-memory span/manipulation — never executive/deployment
// constructs. This is the settled provenance rule (IMPLEMENTATION_PLAN §0.1):
// a gamified battery flatters an engaged participant, so it is authoritative for
// the machinery it can measure validly and is deliberately outranked by passive
// telemetry and self-report for real-world deployment. Every reading it produces
// is therefore on the Capacity axis with Provenance = gamified_battery, which
// scoring.Effective already ranks accordingly.
//
// The package is split into a transport-agnostic protocol (Task + Presenter) and
// a set of concrete tasks (tasks.go). A Presenter supplies stimulus timing and
// response capture; the terminal CLI and a future GUI window each implement one,
// so the same scored tasks run unchanged in either surface. Tests drive a
// scripted Presenter for fully deterministic scoring.
package battery

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/hordruma/spoon/internal/profile/scoring"
)

// Response is one participant answer to a presented stimulus.
type Response struct {
	// Text is the raw response (e.g. "l", "r", or a recalled digit string).
	Text string
	// Latency is the time from stimulus presentation to response submission.
	// It is meaningful only for timed tasks (reaction time, processing speed);
	// span tasks ignore it.
	Latency time.Duration
}

// Presenter is the transport a task uses to interact with a participant. A
// terminal implementation prints and reads stdin; a GUI implementation draws and
// captures precise input timing. Keeping timing on the Presenter side is what
// lets the GUI supply millisecond-accurate latencies the terminal cannot.
type Presenter interface {
	// Instruct shows non-timed guidance before a task's trials begin.
	Instruct(taskName, text string)
	// Stimulus waits foreperiod, presents prompt, then captures one response.
	// The returned Latency is measured from the end of the foreperiod (when the
	// stimulus becomes visible) to submission. A variable foreperiod is what
	// prevents a participant from anticipating reaction-time stimuli.
	Stimulus(prompt string, foreperiod time.Duration) (Response, error)
}

// TaskResult is one subtest's outcome: the raw metrics gathered plus a single
// normalized capacity value in [0,1] (higher = stronger machinery).
type TaskResult struct {
	TaskID     string                `json:"taskId"`
	Name       string                `json:"name"`
	Dimension  string                `json:"dimension"`
	Axis       scoring.Axis          `json:"axis"`
	Kind       scoring.ConstructKind `json:"kind"`
	Raw        map[string]float64    `json:"raw"`
	Normalized float64               `json:"normalized"`
}

// Task is one subtest of the battery.
type Task interface {
	ID() string
	Name() string
	Dimension() string
	Instructions() string
	// Run administers the task through the presenter and scores the result. rng
	// drives stimulus generation; seeding it deterministically makes a run
	// reproducible (used in tests and for a fixed practice sequence).
	Run(p Presenter, rng *rand.Rand) (TaskResult, error)
}

// Standard is the four-task quick battery. All four are raw-capacity measures.
func Standard() []Task {
	return []Task{
		simpleReactionTime{},
		choiceReactionTime{},
		digitSpan{backward: false},
		digitSpan{backward: true},
	}
}

// Run administers each task in order and returns their results. A task error
// aborts the battery (fail-loud): a half-administered battery must not be
// silently scored as if complete.
func Run(p Presenter, rng *rand.Rand, tasks []Task) ([]TaskResult, error) {
	results := make([]TaskResult, 0, len(tasks))
	for _, task := range tasks {
		p.Instruct(task.Name(), task.Instructions())
		res, err := task.Run(p, rng)
		if err != nil {
			return nil, fmt.Errorf("battery: task %s: %w", task.ID(), err)
		}
		results = append(results, res)
	}
	return results, nil
}

// -- normalization helpers ----------------------------------------------------

// clamp01 constrains v to [0,1].
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// linNorm maps value linearly onto [0,1] such that best→1 and worst→0. It works
// for both directions: for reaction time best<worst (faster is better), for span
// best>worst (longer is better).
func linNorm(value, worst, best float64) float64 {
	if best == worst {
		return 0
	}
	return clamp01((value - worst) / (best - worst))
}

// medianDuration returns the median of the durations (0 for an empty slice). It
// sorts a copy, leaving the caller's slice untouched.
func medianDuration(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), ds...)
	// insertion sort: n is tiny (a handful of trials) and this avoids a sort
	// import for one call site.
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j-1] > sorted[j]; j-- {
			sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
		}
	}
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}
