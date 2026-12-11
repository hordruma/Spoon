// SPDX-License-Identifier: Apache-2.0

// Package tui is Spoon's interactive terminal session: a streaming transcript,
// inline tool cards, the risk gate as an in-place prompt, the profile's
// adapters made visible as they fire, and slash commands for everything the
// one-shot CLI exposes. It owns no policy: the engine, adapters, registry and
// store are handed in by the CLI and driven here.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/hordruma/spoon/internal/engine"
	"github.com/hordruma/spoon/internal/events"
	"github.com/hordruma/spoon/internal/profile/store"
	"github.com/hordruma/spoon/internal/session"
)

// Config is everything the session needs from the CLI. Provider construction
// stays in the CLI (it knows the env and key rules); the session asks for a
// new provider through ProviderFactory when the user switches with /provider.
type Config struct {
	Provider        engine.Provider
	ProviderName    string
	Model           string
	MaxTokens       int
	ProviderFactory func(name string) (engine.Provider, error)
	DefaultModelFor func(provider string) string
	DefaultTokens   func(provider string) int

	Registry *engine.Registry
	Bus      *events.Bus
	// Adapters are the profile-driven adapter names already registered on the
	// registry; shown in the status line so the person sees what scaffolds
	// this session.
	Adapters []string

	Store     *store.Store // optional; enables /sessions, /resume and persistence
	ProfileID string
	Workspace string
	System    string
	Version   string

	AutoApprove bool
	// SessionID and History resume an earlier conversation.
	SessionID string
	History   []engine.Message
	Title     string
}

// Run starts the terminal session and blocks until the person quits.
func Run(ctx context.Context, cfg Config) error {
	m := newModel(ctx, cfg)
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithAltScreen())
	m.program = p
	m.send = p.Send
	if cfg.Bus != nil {
		ch, unsub := cfg.Bus.Subscribe()
		defer unsub()
		go func() {
			for ev := range ch {
				p.Send(eventMsg{ev})
			}
		}()
	}
	_, err := p.Run()
	return err
}

// -- messages -----------------------------------------------------------------

type deltaMsg string
type eventMsg struct{ ev events.Event }
type runDoneMsg struct {
	err   error
	since int // history length when the turn began
}
type confirmMsg struct {
	req   engine.ConfirmRequest
	reply chan bool
}

// -- transcript entries ---------------------------------------------------------

type kind int

const (
	kindUser kind = iota
	kindAssistant
	kindTool
	kindNote
	kindError
	kindSystem
)

type entry struct {
	kind    kind
	title   string // tool name, note source
	text    string
	isError bool
	at      time.Time
}

// -- model ----------------------------------------------------------------------

type model struct {
	ctx     context.Context
	cfg     Config
	program *tea.Program
	send    func(tea.Msg) // program.Send; a seam so tests can collect messages

	vp      viewport.Model
	input   textarea.Model
	spin    spinner.Model
	width   int
	height  int
	ready   bool
	entries []entry
	stream  strings.Builder // assistant text being streamed for the current turn
	err     string

	sess      *engine.Session
	sessionID string
	title     string
	persisted int // number of history messages already written to the store

	running    bool
	cancelTurn context.CancelFunc
	pending    *confirmMsg
	autoYes    bool

	steps     int
	inTokens  int
	outTokens int
	lastNote  string
	quitArmed bool
}

var (
	styleUser      = lipgloss.NewStyle().Foreground(lipgloss.Color("12")).Bold(true)
	styleAssistant = lipgloss.NewStyle()
	styleTool      = lipgloss.NewStyle().Foreground(lipgloss.Color("8")).BorderLeft(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(lipgloss.Color("8")).PaddingLeft(1)
	styleToolName  = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	styleNote      = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Italic(true)
	styleErr       = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	styleSystem    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	styleStatus    = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("7"))
	styleStatusHot = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("11"))
	styleGate      = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("9")).Bold(true).Padding(0, 1)
	styleHeader    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
)

func newModel(ctx context.Context, cfg Config) *model {
	in := textarea.New()
	in.Placeholder = "Ask Spoon to do something, or type /help"
	in.Prompt = "› "
	in.ShowLineNumbers = false
	in.SetHeight(3)
	in.CharLimit = 0
	in.Focus()
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	now := time.Now()
	id := cfg.SessionID
	if id == "" {
		id = fmt.Sprintf("chat-%d", now.UnixNano())
	}
	m := &model{
		ctx:       ctx,
		cfg:       cfg,
		input:     in,
		spin:      sp,
		autoYes:   cfg.AutoApprove,
		sessionID: id,
		title:     cfg.Title,
		sess: &engine.Session{
			System:  cfg.System,
			History: append([]engine.Message(nil), cfg.History...),
			Ledger:  session.New(id, now),
		},
		persisted: len(cfg.History),
	}
	if len(cfg.History) > 0 {
		m.entries = append(m.entries, entry{kind: kindSystem, text: fmt.Sprintf("Resumed session %s (%d messages)", id, len(cfg.History))})
		for _, msg := range cfg.History {
			m.entriesFromMessage(msg)
		}
	} else {
		m.entries = append(m.entries, entry{kind: kindSystem, text: m.banner()})
	}
	return m
}

func (m *model) banner() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Spoon %s · %s/%s · workspace %s", m.cfg.Version, m.cfg.ProviderName, m.cfg.Model, m.cfg.Workspace)
	if m.cfg.ProfileID != "" {
		fmt.Fprintf(&b, "\nprofile %s", m.cfg.ProfileID)
		if len(m.cfg.Adapters) > 0 {
			fmt.Fprintf(&b, " · scaffolds: %s", strings.Join(m.cfg.Adapters, ", "))
		} else {
			b.WriteString(" · no adapters active")
		}
	}
	b.WriteString("\nEnter sends · ctrl+j newline · esc cancels a running turn · /help for commands")
	return b.String()
}

func (m *model) entriesFromMessage(msg engine.Message) {
	switch msg.Role {
	case engine.RoleUser:
		if msg.Text == "" {
			return
		}
		if msg.Origin != "" {
			// Scaffolding and loop recovery speak in the user role on the wire;
			// on screen they are notes, never the person's words.
			m.entries = append(m.entries, entry{kind: kindNote, title: msg.Origin, text: clip(strings.SplitN(msg.Text, "\n", 2)[0], 100)})
			return
		}
		m.entries = append(m.entries, entry{kind: kindUser, text: msg.Text})
	case engine.RoleAssistant:
		if msg.Text != "" {
			m.entries = append(m.entries, entry{kind: kindAssistant, text: msg.Text})
		}
		for _, tc := range msg.ToolCalls {
			m.entries = append(m.entries, entry{kind: kindTool, title: tc.Name, text: compactJSON(tc.Input, 200)})
		}
	case engine.RoleTool:
		for _, tr := range msg.ToolResults {
			m.entries = append(m.entries, entry{kind: kindTool, title: "result", text: clip(tr.Content, 400), isError: tr.IsError})
		}
	}
}

func (m *model) Init() tea.Cmd { return textarea.Blink }

// -- update ---------------------------------------------------------------------

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		m.refresh()
		return m, nil

	case tea.KeyMsg:
		if m.pending != nil {
			return m, m.handleGateKey(msg)
		}
		switch msg.Type {
		case tea.KeyCtrlC:
			if m.running {
				m.cancel()
				return m, nil
			}
			if m.quitArmed {
				return m, tea.Quit
			}
			m.quitArmed = true
			m.note("engine", "press ctrl+c again to quit")
			return m, nil
		case tea.KeyEsc:
			if m.running {
				m.cancel()
			}
			return m, nil
		case tea.KeyCtrlJ:
			m.input.InsertString("\n")
			return m, nil
		case tea.KeyEnter:
			text := strings.TrimSpace(m.input.Value())
			if text == "" {
				return m, nil
			}
			m.input.Reset()
			m.quitArmed = false
			if strings.HasPrefix(text, "/") {
				return m, m.command(text)
			}
			if m.running {
				m.note("engine", "a turn is running; esc cancels it")
				return m, nil
			}
			return m, m.submit(text)
		case tea.KeyPgUp, tea.KeyPgDown:
			var cmd tea.Cmd
			m.vp, cmd = m.vp.Update(msg)
			return m, cmd
		}
		m.quitArmed = false

	case deltaMsg:
		m.stream.WriteString(string(msg))
		m.refresh()
		return m, nil

	case eventMsg:
		m.onEvent(msg.ev)
		m.refresh()
		return m, nil

	case confirmMsg:
		m.pending = &msg
		m.refresh()
		return m, nil

	case runDoneMsg:
		m.finishTurn(msg)
		m.refresh()
		return m, nil

	case spinner.TickMsg:
		if m.running {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	cmds = append(cmds, cmd)
	return m, tea.Batch(cmds...)
}

func (m *model) handleGateKey(k tea.KeyMsg) tea.Cmd {
	switch strings.ToLower(k.String()) {
	case "y", "enter":
		m.pending.reply <- true
		m.note("gate", "approved "+m.pending.req.Action)
	case "a":
		m.autoYes = true
		m.pending.reply <- true
		m.note("gate", "approved "+m.pending.req.Action+" and all further gated actions this session (/yes toggles)")
	case "n", "esc", "ctrl+c":
		m.pending.reply <- false
		m.note("gate", "declined "+m.pending.req.Action)
	default:
		return nil
	}
	m.pending = nil
	m.refresh()
	return nil
}

func (m *model) submit(text string) tea.Cmd {
	m.entries = append(m.entries, entry{kind: kindUser, text: text})
	m.sess.History = append(m.sess.History, engine.Message{Role: engine.RoleUser, Text: text})
	if m.title == "" {
		m.title = clip(strings.SplitN(text, "\n", 2)[0], 72)
	}
	since := len(m.sess.History) - 1
	m.running = true
	m.err = ""
	m.stream.Reset()
	turnCtx, cancel := context.WithCancel(m.ctx)
	m.cancelTurn = cancel
	send := m.send
	autoYes := &m.autoYes
	eng := engine.New(m.cfg.Provider, m.cfg.Registry, m.cfg.Bus, engine.Options{
		Model:     m.cfg.Model,
		MaxTokens: m.cfg.MaxTokens,
		OnDelta:   func(d string) { send(deltaMsg(d)) },
		Confirm: func(ctx context.Context, req engine.ConfirmRequest) (bool, error) {
			if *autoYes {
				return true, nil
			}
			reply := make(chan bool, 1)
			send(confirmMsg{req: req, reply: reply})
			select {
			case ok := <-reply:
				return ok, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		},
	})
	sess := m.sess
	m.refresh()
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		err := eng.Run(turnCtx, sess)
		return runDoneMsg{err: err, since: since}
	})
}

func (m *model) cancel() {
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	m.note("engine", "cancelling…")
}

func (m *model) finishTurn(msg runDoneMsg) {
	m.running = false
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}
	// Streamed text was shown live; now replace it with the settled transcript
	// entries for everything the turn appended, so history and screen agree.
	m.stream.Reset()
	m.entries = m.entries[:m.entriesBeforeTurn()]
	for _, h := range m.sess.History[msg.since:] {
		m.entriesFromMessage(h)
	}
	if msg.err != nil {
		if m.ctx.Err() == nil && strings.Contains(msg.err.Error(), context.Canceled.Error()) {
			m.note("engine", "turn cancelled")
		} else {
			m.entries = append(m.entries, entry{kind: kindError, text: msg.err.Error()})
		}
	}
	m.persist()
}

// entriesBeforeTurn finds where the current turn's user entry sits so the
// live tool/notes rendered during the turn can be replaced by the settled
// transcript. Notes emitted during the turn are kept by re-adding them.
func (m *model) entriesBeforeTurn() int {
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].kind == kindUser {
			return i
		}
	}
	return len(m.entries)
}

func (m *model) persist() {
	if m.cfg.Store == nil || m.cfg.ProfileID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.cfg.Store.PutChatSession(ctx, store.ChatSession{
		ID: m.sessionID, ProfileID: m.cfg.ProfileID, Workspace: m.cfg.Workspace,
		Title: m.title, Provider: m.cfg.ProviderName, Model: m.cfg.Model,
	}); err != nil {
		m.note("store", "session not saved: "+err.Error())
		return
	}
	var batch []store.ChatMessage
	for _, h := range m.sess.History[m.persisted:] {
		raw, err := json.Marshal(h)
		if err != nil {
			continue
		}
		batch = append(batch, store.ChatMessage{Role: string(h.Role), Payload: raw})
	}
	if err := m.cfg.Store.AppendChatMessages(ctx, m.sessionID, batch); err != nil {
		m.note("store", "transcript not saved: "+err.Error())
		return
	}
	m.persisted = len(m.sess.History)
}

func (m *model) onEvent(ev events.Event) {
	str := func(k string) string {
		if v, ok := ev.Data[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string) int {
		switch v := ev.Data[k].(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		}
		return 0
	}
	switch ev.Type {
	case "provider.response":
		m.steps++
		m.inTokens += num("in_tokens")
		m.outTokens += num("out_tokens")
		// The streamed text is now settled in history; the live buffer is
		// replaced by the transcript entry at turn end, so keep streaming for
		// subsequent steps from a clean buffer.
		if m.stream.Len() > 0 {
			m.entries = append(m.entries, entry{kind: kindAssistant, text: m.stream.String()})
			m.stream.Reset()
		}
	case "tool.exec":
		// Input is not on the event; the following tool.result pairs with it.
		m.entries = append(m.entries, entry{kind: kindTool, title: ev.Source, text: "running (" + str("risk") + " risk)"})
	case "tool.result":
		isErr, _ := ev.Data["is_error"].(bool)
		m.entries = append(m.entries, entry{kind: kindTool, title: "result", text: str("preview"), isError: isErr})
	case "tool.error":
		m.entries = append(m.entries, entry{kind: kindTool, title: ev.Source, text: str("error"), isError: true})
	case "tool.unknown":
		m.note("engine", fmt.Sprintf("model asked for unknown tool %q; told it the real ones", str("tool")))
	case "adapter.inject":
		m.note(ev.Source, "scaffold injected")
	case "adapter.cooldown":
		m.note(ev.Source, fmt.Sprintf("pausing %dms before a %s action", num("ms"), str("risk")))
	case "adapter.declined":
		m.note(ev.Source, "declined "+str("tool"))
	case "engine.idle_nudge":
		m.note("engine", "model ended its turn without acting; nudged once")
	case "provider.truncated":
		m.note("engine", fmt.Sprintf("reply truncated at max_tokens (%d); asked the model to continue", num("max_tokens")))
	case "provider.context_exhausted":
		m.note("engine", "server context window exhausted")
	case "engine.maxsteps":
		m.note("engine", "step limit reached")
	case "provider.error":
		m.lastNote = "provider error"
	}
}

func (m *model) note(source, text string) {
	m.lastNote = source + ": " + text
	m.entries = append(m.entries, entry{kind: kindNote, title: source, text: text})
}

// -- commands -------------------------------------------------------------------

func (m *model) command(line string) tea.Cmd {
	fields := strings.Fields(line)
	name, args := strings.ToLower(fields[0]), fields[1:]
	arg := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	switch name {
	case "/help", "/?":
		m.system(helpText)
	case "/quit", "/exit", "/q":
		return tea.Quit
	case "/clear", "/new":
		if m.running {
			m.note("engine", "finish or cancel the running turn first")
			break
		}
		m.persist()
		prog, snd, w, h := m.program, m.send, m.width, m.height
		*m = *newModel(m.ctx, withFresh(m.cfg))
		m.program, m.send, m.width, m.height = prog, snd, w, h
		m.layout()
	case "/yes":
		m.autoYes = !m.autoYes
		if m.autoYes {
			m.system("auto-approve ON: gated actions run without asking")
		} else {
			m.system("auto-approve OFF: high-risk actions will ask")
		}
	case "/model":
		if arg == "" {
			m.system("model: " + m.cfg.Model)
			break
		}
		m.cfg.Model = arg
		m.system("model set to " + arg + " for the next turn")
	case "/provider":
		if arg == "" {
			m.system("provider: " + m.cfg.ProviderName)
			break
		}
		if m.cfg.ProviderFactory == nil {
			m.system("provider switching is not available in this build")
			break
		}
		p, err := m.cfg.ProviderFactory(arg)
		if err != nil {
			m.errorf("%v", err)
			break
		}
		m.cfg.Provider, m.cfg.ProviderName = p, arg
		if m.cfg.DefaultModelFor != nil {
			if def := m.cfg.DefaultModelFor(arg); def != "" {
				m.cfg.Model = def
			}
		}
		if m.cfg.DefaultTokens != nil {
			m.cfg.MaxTokens = m.cfg.DefaultTokens(arg)
		}
		m.system(fmt.Sprintf("provider %s · model %s · max tokens %d", m.cfg.ProviderName, m.cfg.Model, m.cfg.MaxTokens))
	case "/tokens":
		var n int
		if _, err := fmt.Sscanf(arg, "%d", &n); err != nil || n <= 0 {
			m.system(fmt.Sprintf("max tokens: %d (usage: /tokens N)", m.cfg.MaxTokens))
			break
		}
		m.cfg.MaxTokens = n
		m.system(fmt.Sprintf("max tokens set to %d", n))
	case "/profile", "/adapt":
		if m.cfg.ProfileID == "" {
			m.system("no profile loaded; start with --profile <id> to scaffold this session")
			break
		}
		if len(m.cfg.Adapters) == 0 {
			m.system("profile " + m.cfg.ProfileID + ": no adapters active")
			break
		}
		m.system("profile " + m.cfg.ProfileID + " · active scaffolds: " + strings.Join(m.cfg.Adapters, ", "))
	case "/tools":
		specs := m.cfg.Registry.ToolSpecs()
		names := make([]string, 0, len(specs))
		for _, s := range specs {
			names = append(names, s.Name)
		}
		sort.Strings(names)
		m.system("tools: " + strings.Join(names, ", "))
	case "/status":
		m.system(m.statusText())
	case "/sessions":
		if m.cfg.Store == nil {
			m.system("no store: start with --profile to enable saved sessions")
			break
		}
		list, err := m.cfg.Store.ChatSessions(m.ctx, m.cfg.ProfileID, 15)
		if err != nil {
			m.errorf("%v", err)
			break
		}
		if len(list) == 0 {
			m.system("no saved sessions yet")
			break
		}
		var b strings.Builder
		for _, c := range list {
			mark := "  "
			if c.ID == m.sessionID {
				mark = "* "
			}
			fmt.Fprintf(&b, "%s%s  %s  %d msgs  %s\n", mark, c.ID, c.UpdatedAt.Local().Format("Jan 2 15:04"), c.Messages, clip(c.Title, 48))
		}
		m.system("sessions (/resume <id>):\n" + strings.TrimRight(b.String(), "\n"))
	case "/resume":
		if m.cfg.Store == nil || len(args) != 1 {
			m.system("usage: /resume <session-id> (see /sessions)")
			break
		}
		if m.running {
			m.note("engine", "finish or cancel the running turn first")
			break
		}
		hdr, ok, err := m.cfg.Store.ChatSession(m.ctx, args[0])
		if err != nil || !ok {
			m.errorf("session %s not found", args[0])
			break
		}
		msgs, err := m.cfg.Store.ChatMessages(m.ctx, hdr.ID)
		if err != nil {
			m.errorf("%v", err)
			break
		}
		var hist []engine.Message
		for _, cm := range msgs {
			var em engine.Message
			if json.Unmarshal(cm.Payload, &em) == nil {
				hist = append(hist, em)
			}
		}
		m.persist()
		cfg := m.cfg
		cfg.SessionID, cfg.History, cfg.Title = hdr.ID, hist, hdr.Title
		prog, snd, w, h := m.program, m.send, m.width, m.height
		*m = *newModel(m.ctx, cfg)
		m.program, m.send, m.width, m.height = prog, snd, w, h
		m.layout()
	default:
		m.system("unknown command " + name + " — /help lists them")
	}
	m.refresh()
	return nil
}

func withFresh(cfg Config) Config {
	cfg.SessionID, cfg.History, cfg.Title = "", nil, ""
	return cfg
}

const helpText = `commands
  /help            this list
  /model <id>      switch model for the next turn
  /provider <name> switch provider (deepseek, anthropic, openai, openrouter, ollama, llama-server)
  /tokens <n>      max output tokens per turn
  /yes             toggle auto-approval of gated (high-risk) actions
  /profile         show the profile and the scaffolds active this session
  /tools           list the tools the model can call
  /status          steps, tokens, model
  /sessions        list saved sessions   /resume <id>  continue one
  /clear           start a new session (the current one is saved)
  /quit            leave
keys
  enter send · ctrl+j newline · esc cancel turn · pgup/pgdn scroll · ctrl+c twice quits
gate
  y approve · n decline · a approve and stop asking this session`

func (m *model) system(text string) {
	m.entries = append(m.entries, entry{kind: kindSystem, text: text})
}
func (m *model) errorf(f string, a ...any) {
	m.entries = append(m.entries, entry{kind: kindError, text: fmt.Sprintf(f, a...)})
}

// -- view -----------------------------------------------------------------------

func (m *model) layout() {
	if m.width == 0 || m.height == 0 {
		return
	}
	inputH := 3
	gateH := 0
	if m.pending != nil {
		gateH = 2
	}
	vpH := m.height - inputH - gateH - 2 // header + status
	if vpH < 3 {
		vpH = 3
	}
	if !m.ready {
		m.vp = viewport.New(m.width, vpH)
		m.ready = true
	} else {
		m.vp.Width, m.vp.Height = m.width, vpH
	}
	m.input.SetWidth(m.width - 2)
	m.input.SetHeight(inputH)
}

func (m *model) refresh() {
	if !m.ready {
		return
	}
	m.layout()
	m.vp.SetContent(m.render())
	m.vp.GotoBottom()
}

func (m *model) render() string {
	w := m.width - 2
	if w < 20 {
		w = 20
	}
	var b strings.Builder
	for _, e := range m.entries {
		switch e.kind {
		case kindUser:
			b.WriteString(styleUser.Render("› ") + wrap(e.text, w-2, "  "))
		case kindAssistant:
			b.WriteString(wrap(e.text, w, ""))
		case kindTool:
			head := styleToolName.Render(e.title)
			body := e.text
			if e.isError {
				body = styleErr.Render(body)
			}
			b.WriteString(styleTool.Width(w).Render(head + " " + body))
		case kindNote:
			b.WriteString(styleNote.Render("↻ " + e.title + " — " + e.text))
		case kindError:
			b.WriteString(styleErr.Render("✗ " + e.text))
		case kindSystem:
			b.WriteString(styleSystem.Render(wrap(e.text, w, "")))
		}
		b.WriteString("\n\n")
	}
	if m.stream.Len() > 0 {
		b.WriteString(wrap(m.stream.String(), w, ""))
		b.WriteString("\n")
	}
	return b.String()
}

func (m *model) View() string {
	if !m.ready {
		return "starting…"
	}
	header := styleHeader.Render(fmt.Sprintf(" spoon · %s", clip(m.title, m.width-10)))
	var gate string
	if m.pending != nil {
		gate = styleGate.Render(fmt.Sprintf("%s risk: %s", m.pending.req.Risk, m.pending.req.Action)) +
			"  " + clip(strings.ReplaceAll(m.pending.req.Details, "\n", " "), m.width-40) +
			"\n" + styleSystem.Render("  y approve · n decline · a approve all this session")
	}
	return strings.Join([]string{header, m.vp.View(), gate, m.input.View(), m.statusLine()}, "\n")
}

func (m *model) statusText() string {
	tok := fmt.Sprintf("%s in / %s out", human(m.inTokens), human(m.outTokens))
	parts := []string{m.cfg.ProviderName + "/" + m.cfg.Model, fmt.Sprintf("step %d", m.steps), tok}
	if m.cfg.ProfileID != "" {
		parts = append(parts, "profile "+m.cfg.ProfileID)
	}
	if m.autoYes {
		parts = append(parts, "auto-approve")
	}
	return strings.Join(parts, " · ")
}

func (m *model) statusLine() string {
	left := " " + m.statusText()
	if m.running {
		left = " " + m.spin.View() + left
	}
	right := ""
	if m.lastNote != "" {
		right = clip(m.lastNote, m.width/2) + " "
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	line := left + strings.Repeat(" ", gap) + right
	if m.pending != nil {
		return styleStatusHot.Width(m.width).Render(line)
	}
	return styleStatus.Width(m.width).Render(line)
}

// -- helpers ----------------------------------------------------------------------

func clip(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func compactJSON(raw json.RawMessage, n int) string {
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return clip(string(raw), n)
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		s, ok := v[k].(string)
		if !ok {
			b, _ := json.Marshal(v[k])
			s = string(b)
		}
		parts = append(parts, k+"="+clip(strings.ReplaceAll(s, "\n", "⏎"), 80))
	}
	return clip(strings.Join(parts, " "), n)
}

func human(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// wrap hard-wraps text at width, preserving existing newlines and prefixing
// continuation lines with indent.
func wrap(text string, width int, indent string) string {
	if width <= 0 {
		return text
	}
	var out []string
	for i, line := range strings.Split(text, "\n") {
		prefix := ""
		if i > 0 {
			prefix = indent
		}
		for len([]rune(line)) > width {
			r := []rune(line)
			cut := width
			for j := width; j > width/2; j-- {
				if r[j] == ' ' {
					cut = j
					break
				}
			}
			out = append(out, prefix+string(r[:cut]))
			line = strings.TrimLeft(string(r[cut:]), " ")
			prefix = indent
		}
		out = append(out, prefix+line)
	}
	return strings.Join(out, "\n")
}
