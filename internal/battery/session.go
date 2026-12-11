// SPDX-License-Identifier: Apache-2.0

package battery

import (
	"errors"
	"math/rand"
	"strings"
	"time"
)

// ErrCanceled is returned by a Session's Start/Submit once the session has been
// canceled. It lets a caller distinguish a deliberate abandon from a task error.
var ErrCanceled = errors.New("battery: session canceled")

// PromptKind classifies a stimulus so a surface can choose the right input mode
// without re-parsing task internals: a timed reaction, a two-choice reaction, or
// a memorize-then-recall span.
type PromptKind string

const (
	// KindSimpleRT is a single reveal-and-react stimulus: respond on any key.
	KindSimpleRT PromptKind = "simple_rt"
	// KindChoiceRT is a left/right discrimination: respond with l or r.
	KindChoiceRT PromptKind = "choice_rt"
	// KindMemorize is a digit-span trial: memorize the shown digits, then recall.
	KindMemorize PromptKind = "memorize"
)

// Prompt is one stimulus a Session is currently blocked on, described richly
// enough for a GUI to render it and time the response. The foreperiod has
// already elapsed server-side by the time a Prompt is handed out, so the surface
// starts its latency clock the instant it renders the stimulus.
type Prompt struct {
	TaskName     string        `json:"taskName"`
	Instructions string        `json:"instructions"`
	Stimulus     string        `json:"stimulus"`
	Kind         PromptKind    `json:"kind"`
	Timed        bool          `json:"timed"`
	FirstOfTask  bool          `json:"firstOfTask"`
	Foreperiod   time.Duration `json:"foreperiod"`
}

// Step is the outcome of advancing a Session: either the next Prompt, or the
// completed battery's TaskResults once Done is true.
type Step struct {
	Prompt  Prompt       `json:"prompt"`
	Done    bool         `json:"done"`
	Results []TaskResult `json:"results"`
}

// Session administers the standard battery one stimulus at a time so a GUI can
// supply precise, event-measured latencies. It runs battery.Run in a goroutine
// and blocks on each Stimulus until the caller Submits a response, turning the
// synchronous Presenter protocol into a stepwise Start/Submit surface.
type Session struct {
	rng       *rand.Rand
	tasks     []Task
	presenter *sessionPresenter

	prompts   chan Prompt
	responses chan Response
	cancel    chan struct{}
	done      chan sessionOutcome

	started  bool
	finished bool
	canceled bool
}

type sessionOutcome struct {
	results []TaskResult
	err     error
}

// SessionOption customizes a Session at construction. It exists so tests can
// disable the real foreperiod sleep and run deterministically without waiting
// out several seconds of anticipation delays.
type SessionOption func(*sessionPresenter)

// WithSleep overrides the foreperiod sleep function (default time.Sleep). Passing
// a no-op makes a session advance instantly, which is what unit tests want.
func WithSleep(sleep func(time.Duration)) SessionOption {
	return func(p *sessionPresenter) { p.sleep = sleep }
}

// NewSession builds a stepwise session over the given tasks. rng drives stimulus
// generation exactly as in battery.Run; seed it deterministically for a
// reproducible sequence.
func NewSession(rng *rand.Rand, tasks []Task, opts ...SessionOption) *Session {
	prompts := make(chan Prompt)
	responses := make(chan Response)
	cancel := make(chan struct{})
	p := &sessionPresenter{prompts: prompts, responses: responses, cancel: cancel, sleep: time.Sleep}
	for _, opt := range opts {
		opt(p)
	}
	return &Session{
		rng: rng, tasks: tasks, presenter: p,
		prompts: prompts, responses: responses, cancel: cancel,
		// Buffered so the driving goroutine can always report its outcome and
		// exit even if the caller has abandoned the session: no goroutine leak.
		done: make(chan sessionOutcome, 1),
	}
}

// Start launches the battery and returns its first stimulus. The call blocks for
// the first foreperiod (applied server-side) before returning the prompt.
func (s *Session) Start() (Prompt, error) {
	if s.started {
		return Prompt{}, errors.New("battery: session already started")
	}
	s.started = true
	go func() {
		results, err := Run(s.presenter, s.rng, s.tasks)
		s.done <- sessionOutcome{results: results, err: err}
	}()
	step, err := s.await()
	if err != nil {
		return Prompt{}, err
	}
	if step.Done {
		return Prompt{}, errors.New("battery: no stimuli produced")
	}
	return step.Prompt, nil
}

// Submit delivers the participant's response to the current stimulus and returns
// the next Step. latency is meaningful only for timed prompts; span prompts
// ignore it. When the returned Step has Done set, Results holds all TaskResults.
func (s *Session) Submit(text string, latency time.Duration) (Step, error) {
	if s.canceled {
		return Step{}, ErrCanceled
	}
	if !s.started {
		return Step{}, errors.New("battery: session not started")
	}
	if s.finished {
		return Step{}, errors.New("battery: session already finished")
	}
	select {
	case s.responses <- Response{Text: text, Latency: latency}:
	case out := <-s.done:
		s.finished = true
		return Step{Done: true, Results: out.results}, out.err
	case <-s.cancel:
		return Step{}, ErrCanceled
	}
	return s.await()
}

// Cancel unblocks the driving goroutine and marks the session finished. It is
// safe to call multiple times and from a different goroutine than Submit.
func (s *Session) Cancel() {
	if s.canceled {
		return
	}
	s.canceled = true
	close(s.cancel)
}

// await waits for the goroutine to present the next stimulus or to finish.
func (s *Session) await() (Step, error) {
	select {
	case pr := <-s.prompts:
		return Step{Prompt: pr}, nil
	case out := <-s.done:
		s.finished = true
		return Step{Done: true, Results: out.results}, out.err
	case <-s.cancel:
		return Step{}, ErrCanceled
	}
}

// sessionPresenter is the bridge between battery.Run's synchronous Presenter
// protocol and the Session's channels. Instruct records the task heading to
// attach to the next stimulus; Stimulus sleeps the foreperiod, publishes the
// prompt, and blocks for the response the surface measured.
type sessionPresenter struct {
	prompts   chan Prompt
	responses chan Response
	cancel    chan struct{}
	sleep     func(time.Duration)

	taskName     string
	instructions string
	firstPending bool
}

func (p *sessionPresenter) Instruct(taskName, text string) {
	p.taskName = taskName
	p.instructions = text
	p.firstPending = true
}

func (p *sessionPresenter) Stimulus(prompt string, foreperiod time.Duration) (Response, error) {
	if foreperiod > 0 {
		p.sleep(foreperiod)
	}
	kind, timed := classifyPrompt(prompt)
	out := Prompt{
		TaskName:     p.taskName,
		Instructions: p.instructions,
		Stimulus:     prompt,
		Kind:         kind,
		Timed:        timed,
		FirstOfTask:  p.firstPending,
		Foreperiod:   foreperiod,
	}
	p.firstPending = false
	select {
	case p.prompts <- out:
	case <-p.cancel:
		return Response{}, ErrCanceled
	}
	select {
	case resp := <-p.responses:
		return resp, nil
	case <-p.cancel:
		return Response{}, ErrCanceled
	}
}

// classifyPrompt derives the input mode from a stimulus string. It mirrors the
// scripted presenter in battery_test.go so both surfaces read the same tasks
// without the tasks having to advertise a machine-readable kind.
func classifyPrompt(prompt string) (PromptKind, bool) {
	switch {
	case strings.Contains(prompt, "Memorize"):
		return KindMemorize, false
	case strings.Contains(prompt, "◀") || strings.Contains(prompt, "▶"):
		return KindChoiceRT, true
	default:
		return KindSimpleRT, true
	}
}
