package main

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// liveMsg carries the current uncommitted turn segment (streaming text +
// tool lines) into the model's live region above the input.
type liveMsg string

// commitMsg carries a finished segment to commit into the terminal's own
// scrollback (via tea.Println), so it persists past exit, scrolls
// natively, and is copy/paste-able.
type commitMsg string

// usageMsg carries the finished turn's token usage so the status line can show
// a live context gauge. Sent by the observers on HostTurnDone.
type usageMsg struct{ in, out int }

// openOverlayMsg opens an interactive overlay (the /mcp server panel, the
// /sessions picker) in the bottom region instead of committing the command's
// result to scrollback. It pushes onto the dialog stack, so an overlay opened
// from within another overlay nests above it (issue 1095, 1063 C4). Sent from
// the dispatch goroutine when a command returns an interactive-picker shape.
type openOverlayMsg struct{ ov *overlayModel }

// closeOverlaysMsg closes the whole dialog stack and returns focus to the
// prompt. The dispatch goroutine sends it when an overlay action produced a
// non-overlay result (e.g. resuming a session). The dialog's job is done, so it
// dismisses rather than leaving a stale stack. A no-op when nothing is open.
type closeOverlaysMsg struct{}

// formatStatus is the pure status-line renderer (model · session · tokens ·
// gauge), split out so it is testable without a live App.
func formatStatus(model, session, approval string, u usageMsg, window int) string {
	if session == "" {
		session = "no session"
	}
	parts := []string{"model " + model}
	if approval != "" {
		parts = append(parts, "approvals "+approval)
	}
	// A server's session id is long, and a narrow terminal cuts the end.
	parts = append(parts, "session "+session)
	if u.in > 0 || u.out > 0 {
		parts = append(parts, fmt.Sprintf("ctx %d↑ %d↓ tok", u.in, u.out))
	}
	if window > 0 && u.in > 0 {
		left := 100 * (window - u.in) / window
		if left < 0 {
			left = 0
		}
		parts = append(parts, fmt.Sprintf("%d%% ctx left", left))
	}
	return strings.Join(parts, " · ")
}

// tuiObserver is the host.Observer for inline TUI mode, and the App renders
// through it. It forwards each HostEvent to the built-in terminal renderer.
// The renderer writes to a buffer, so all formatting is reused. Then the
// observer either streams the growing turn into the model's live region or
// commits a finished segment to the terminal scrollback. Inline mode has no
// alt-screen and keeps the transcript in the real terminal buffer. So native
// scroll and copy/paste work, and the transcript survives exit.
// HostRunnerEvent accumulates live. Every other event closes a segment and
// commits.
//
// The committed segment is split into blocks. Assistant prose renders through
// glamour once at commit (issue 1063 B2), and tool/thinking lines pass through
// verbatim. Glamour-ing the whole turn would mangle the dim ⚙/✓ tool lines.
// Streaming output in the live region is raw, and glamour only touches a
// finished block.
type tuiObserver struct {
	mu   sync.Mutex
	buf  *bytes.Buffer
	term host.Observer
	prog *tea.Program

	md       *mdRenderer
	renderMD func(string) string // == md.render; swapped in tests
	results  *results
	blocks   []segBlock      // the current turn's committed blocks
	prose    strings.Builder // the open assistant-prose run (raw markdown)
	step     int             // the model call that is writing it
	lastRaw  string          // raw markdown of the last committed assistant turn (ctrl+o, 1083)
}

// segBlock is one span of a committed turn: assistant prose (raw markdown,
// rendered through glamour at commit) or a meta line (tool/thinking output,
// already terminal-formatted, passed through verbatim).
type segBlock struct {
	prose bool
	text  string
	step  int // the model call that wrote the prose
}

func newTUIObserver(colorEnabled bool) *tuiObserver {
	buf := &bytes.Buffer{}
	md := newMDRenderer(colorEnabled)
	res := newResults(colorEnabled)
	return &tuiObserver{buf: buf, results: res, term: host.NewTerminalRendererColor(buf, colorEnabled, host.WithToolResults(res.draw)), md: md, renderMD: md.render}
}

// setWidth fans the terminal width to the markdown renderer so committed
// blocks word-wrap to the current terminal (called from tea.WindowSizeMsg).
func (s *tuiObserver) setWidth(w int) {
	s.md.setWidth(w)
	s.results.setWidth(w)
}

// shown implements linkSurface.
func (s *tuiObserver) shown() *results { return s.results }

// flushProse closes any open assistant-prose run into a block.
func (s *tuiObserver) flushProse() {
	if s.prose.Len() > 0 {
		s.blocks = append(s.blocks, segBlock{prose: true, text: s.prose.String(), step: s.step})
		s.prose.Reset()
	}
}

// withdraw takes back the prose that step wrote, from the blocks and from the
// live region, which shows the same text. Prose that already went to the
// scrollback stays there.
func (s *tuiObserver) withdraw(step int) {
	s.flushProse()
	s.blocks = slices.DeleteFunc(s.blocks, func(b segBlock) bool { return b.prose && b.step == step })
	s.buf.Reset()
	for _, b := range s.blocks {
		s.buf.WriteString(b.text)
	}
}

// rawProse joins the raw markdown of the prose blocks (assistant text), and it
// skips meta blocks (tool lines, the turn footer). A ctrl+o dump reprints this
// source, so it copies as real markdown, not glamour's rendered text.
func rawProse(blocks []segBlock) string {
	var out []string
	for _, b := range blocks {
		if b.prose {
			if t := strings.TrimRight(b.text, "\n"); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, "\n")
}

// rawDump returns the raw markdown of the last committed assistant turn (empty
// before any turn), for the inline ctrl+o copy-fidelity dump (issue 1083).
func (s *tuiObserver) rawDump() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRaw
}

// renderBlocks builds the committed segment: prose blocks through glamour,
// meta blocks verbatim, joined in order with blank-trimmed edges.
func (s *tuiObserver) renderBlocks() string {
	var out []string
	for _, b := range s.blocks {
		text := b.text
		if b.prose {
			text = s.results.prose(text, s.renderMD)
		}
		if text = strings.TrimRight(text, "\n"); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n")
}

// isBoundary reports whether an event closes a scrollback segment. Every
// discrete event commits immediately. The streaming turn (HostRunnerEvent) and
// nested sub-agent activity (HostSubAgentEvent) accumulate live. So the
// sub-agent's tree-gutter lines nest under the main turn instead of committing
// as fragmented separate blocks (issue 1063 B4).
func isBoundary(k host.HostEventKind) bool {
	return k != host.HostRunnerEvent && k != host.HostSubAgentEvent
}

// attach gives the observer the program that its messages go to.
func (s *tuiObserver) attach(p *tea.Program) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prog = p
}

// restart implements linkSurface.
func (s *tuiObserver) restart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Reset()
	s.blocks = nil
	s.prose.Reset()
	s.results.reset()
}

func (s *tuiObserver) program() *tea.Program {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prog
}

func (s *tuiObserver) On(ev host.HostEvent) {
	msgs := s.fold(ev)
	prog := s.program()
	if prog == nil {
		return
	}
	for _, m := range msgs {
		prog.Send(m)
	}
}

// fold turns one HostEvent into tea messages for the model. Mid-turn it sends a
// live update, and at a boundary it sends a usage + commit pair. It is separate
// from On, so tests can assert the prose/meta split without a running program.
func (s *tuiObserver) fold(ev host.HostEvent) []tea.Msg {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.Kind == host.HostRunnerEvent && ev.RunnerEvent.Kind == agent.EventTextWithdrawn && ev.RunnerEvent.Text == "" {
		s.withdraw(ev.RunnerEvent.Step)
	}
	before := s.buf.Len()
	s.term.On(ev)
	live := s.buf.String()
	var msgs []tea.Msg

	switch {
	case isBoundary(ev.Kind):
		// The boundary event's own output is meta, such as a turn footer, a
		// command result or an info line. Close any open prose, fold it in, then
		// render the turn.
		s.flushProse()
		if tail := live[before:]; tail != "" {
			s.blocks = append(s.blocks, segBlock{text: tail})
		}
		// Capture this turn's raw assistant markdown for the ctrl+o raw dump
		// (issue 1083). Only prose blocks count, and tool / footer meta is
		// excluded. A turn with no prose (a bare command result) leaves the
		// previous dump in place.
		if raw := rawProse(s.blocks); raw != "" {
			s.lastRaw = raw
		}
		commit := s.renderBlocks()
		s.blocks = nil
		s.buf.Reset()
		if ev.Kind == host.HostTurnDone && ev.Result != nil {
			msgs = append(msgs, usageMsg{in: ev.Result.Usage.InputTokens, out: ev.Result.Usage.OutputTokens})
		}
		msgs = append(msgs, commitMsg(commit))
	case ev.Kind == host.HostRunnerEvent && ev.RunnerEvent.Kind == agent.EventTextDelta:
		// Assistant prose accumulates raw; glamour is applied once at commit.
		s.step = ev.RunnerEvent.Step
		s.prose.WriteString(ev.RunnerEvent.Text)
		msgs = append(msgs, liveMsg(live))
	default:
		// A tool / thinking line: close open prose, keep the formatted line verbatim.
		s.flushProse()
		s.blocks = append(s.blocks, segBlock{text: live[before:]})
		msgs = append(msgs, liveMsg(live))
	}
	return msgs
}

// tuiModel is the inline bubbletea Model. It has an editable input at the
// bottom (bubbles textarea) with up/down history and slash-command tab
// completion, and a live region that shows the in-flight turn. Finished
// segments commit to the terminal's own scrollback, not a managed
// viewport, so the terminal's native scroll and selection work. All
// behavior routes through the link. The model is pure
// presentation.
type tuiModel struct {
	cols, rows int // the terminal's size
	link       *link
	surface    *tuiObserver
	ta         textarea.Model
	keys       appKeys
	help       help.Model
	modalHost  // an open interactive dialog (/mcp, /sessions) as the focused layer
	asks       askPanel
	turnState
	out     *printer
	showAll bool // ? toggled the full-help view
	history []string
	histIdx int // len(history) == "not navigating"
	// sendSteer, when set, replaces link.send for input typed during a
	// turn; tests use it.
	sendSteer                func(line string)
	pending                  string
	usage                    usageMsg // last turn's tokens, for the status line
	window                   int      // context window for the "N% left" gauge (0 = off)
	model, session, approval string   // from the last statusMsg, for the status line
}

// newPromptArea builds the input textarea for both TUI surfaces (inline and
// notebook). The readline keybindings are defined here, so both surfaces get
// them. Issue #1065 added Ctrl word-nav, so word motion works without
// Option-as-Meta.
func newPromptArea() textarea.Model {
	ta := textarea.New()
	ta.Placeholder = "message, or /command (Tab completes, ↑↓ history, /keys for editing keys)"
	ta.Prompt = "› "
	ta.ShowLineNumbers = false
	ta.SetHeight(2)
	// The default KeyMap binds word navigation to Meta only (alt+←/→, alt+b/f).
	// That does nothing on terminals that don't send Option as Meta, which is
	// the macOS default. Add the Ctrl variants so word motion works out of the
	// box. The alt bindings remain for those who have Meta enabled.
	ta.KeyMap.WordForward.SetKeys(append(ta.KeyMap.WordForward.Keys(), "ctrl+right")...)
	ta.KeyMap.WordBackward.SetKeys(append(ta.KeyMap.WordBackward.Keys(), "ctrl+left")...)
	// Enter submits, because both surfaces intercept it. So rebind "insert
	// newline" off Enter and onto keys that reach the textarea. ctrl+j (keyLF)
	// works reliably everywhere. shift+enter works only in terminals that
	// disambiguate it (kitty keyboard protocol), and alt+enter works in most
	// others.
	ta.KeyMap.InsertNewline.SetKeys("ctrl+j", "shift+enter", "alt+enter")
	ta.Focus()
	return ta
}

func newTUIModel(l *link, surface *tuiObserver, window int) tuiModel {
	m := tuiModel{link: l, out: &printer{}, surface: surface, ta: newPromptArea(), keys: newAppKeys(), help: help.New(), window: window}
	m.histIdx = 0
	m.keys.Stop = stopBinding("esc", l.stopName())
	if l != nil {
		m.asks.respond = l.answer
	}
	return m
}

func (m tuiModel) Init() tea.Cmd { return textarea.Blink }

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.cols, m.rows = msg.Width, msg.Height
		m.ta.SetWidth(msg.Width)
		if m.surface != nil {
			m.surface.setWidth(msg.Width)
		}
		m.setWidth(msg.Width) // reflow the modal layer if one is open
		return m, nil

	case openOverlayMsg:
		m.push(msg.ov, m.ta.Width()) // nests above the current overlay, if any
		m.ta.Blur()                  // focus goes to the overlay
		return m, nil

	case closeOverlaysMsg:
		// A non-overlay command result closes the whole dialog stack and returns
		// focus to the prompt. A no-op when nothing is open.
		if m.active() {
			m.clear()
			m.ta.Focus()
		}
		return m, nil

	case askMsg:
		text := m.asks.show(msg)
		return m, m.out.print(text)

	case askGoneMsg:
		line := m.asks.gone(msg)
		return m, m.out.print(line)

	case askFailedMsg:
		return m, m.out.print("  the answer wasn't used: " + msg.err.Error())

	case liveMsg:
		m.pending = string(msg)
		return m, nil

	case commitMsg:
		m.pending = ""
		text := strings.TrimRight(string(msg), "\n")
		if text == "" {
			return m, nil
		}
		return m, m.out.print(text)

	case printedMsg:
		return m, m.out.next()

	case turnBeganMsg:
		m.began(msg.id)
		return m, nil

	case turnDoneMsg:
		m.done(msg.id)
		return m, nil

	case userInputMsg:
		if msg.mine && msg.steer {
			return m, nil // steerTurn already showed it
		}
		return m, m.out.print("› " + msg.text + msg.from())

	case turnRefusedMsg:
		line := m.refused(msg)
		return m, m.out.print(line)

	case noticeMsg:
		return m, m.out.print(string(msg))

	case resultMsg:
		return m, m.out.print(string(msg))

	case shareMsg:
		return m, m.out.print(shareText(msg.links, m.cols, m.rows))

	case restartMsg:
		m.pending, m.asks.open, m.turnState = "", nil, turnState{}
		return m, m.out.print("the session changed, showing it from the start")

	case statusMsg:
		m.model, m.session, m.approval = msg.model, msg.session, msg.approval
		return m, nil

	case completedMsg:
		if m.ta.Value() == msg.from {
			m.ta.SetValue(msg.to)
			m.ta.CursorEnd()
		}
		return m, nil

	case usageMsg:
		m.usage = msg
		return m, nil

	case tea.KeyMsg:
		// Ctrl+C always quits, even with an overlay open.
		if key.Matches(msg, m.keys.Quit) {
			return m, tea.Quit
		}
		if m.keys.stops(msg, m.turn, m.asks.asking() || m.active()) {
			m.link.stop(m.turn)
			return m, nil
		}
		if m.asks.asking() {
			line, cmd := m.asks.key(msg)
			return m, tea.Batch(m.out.print(line), cmd)
		}
		// While a dialog is open it owns the keyboard (focus routing). A key can
		// navigate, dismiss, or act. Esc dismisses by popping one level, back to
		// the parent overlay or the prompt. An action dispatches a command line,
		// and its result nests a new overlay or closes the stack. submit and the
		// dispatch goroutine handle that result.
		if m.active() {
			out := m.top().handleKey(msg)
			switch {
			case out.Dismiss:
				m.pop()
				if !m.active() {
					m.ta.Focus()
				}
			case out.Edit:
				m.clear()
				m.ta.SetValue(out.Line)
				m.ta.CursorEnd()
				m.ta.Focus()
			case out.Line != "":
				return m.submit(out.Line)
			}
			return m, nil
		}
		switch {
		case key.Matches(msg, m.keys.Help) && m.ta.Value() == "":
			// `?` toggles full help only on an empty prompt, so it is still typeable
			// mid-message.
			m.showAll = !m.showAll
			return m, nil
		case key.Matches(msg, m.keys.Raw):
			// ctrl+o dumps the last assistant turn as raw markdown to scrollback.
			// Inline commits are immutable, so we reprint the source rather than
			// re-render in place. Notebook mode has the in-place toggle. Issue 1083.
			return m, m.dumpRaw()
		case key.Matches(msg, m.keys.Send):
			if m.running {
				return m.steerTurn()
			}
			line := strings.TrimSpace(m.ta.Value())
			if line == "" {
				return m, nil
			}
			m.ta.Reset()
			m.history = append(m.history, line)
			m.histIdx = len(m.history)
			return m.submit(line)
		case key.Matches(msg, m.keys.Complete):
			return m, m.link.complete(m.ta.Value())
		case key.Matches(msg, m.keys.History):
			// up/down recall history; a miss falls through to cursor motion
			dir := -1
			if msg.String() == "down" {
				dir = 1
			}
			if m.recallHistory(dir) {
				return m, nil
			}
		}
	}
	// the input gets the rest (editing, cursor motion)
	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	return m, cmd
}

func (m tuiModel) View() string {
	// Only the live region + input are managed. The committed transcript is
	// in the terminal's own scrollback above this frame.
	var b strings.Builder
	if m.pending != "" {
		b.WriteString(strings.TrimRight(m.pending, "\n"))
		b.WriteString("\n")
	}
	if m.asks.asking() {
		b.WriteString(m.asks.view())
		return b.String()
	}
	// An open dialog takes over the managed region above the input.
	if m.active() {
		b.WriteString(m.view(m.ta.View()))
		return b.String()
	}
	status := formatStatus(m.model, m.session, m.approval, m.usage, m.window)
	if m.running {
		status = "working… · " + status
	}
	b.WriteString(lipgloss.NewStyle().Faint(true).Render(status))
	b.WriteString("\n")
	if m.showAll {
		b.WriteString(m.help.FullHelpView(m.keys.fullHelp()))
	} else {
		bar := m.keys.insertBar()
		if m.turn != "" {
			bar = m.keys.runningBar()
		}
		b.WriteString(m.help.ShortHelpView(bar))
	}
	b.WriteString("\n")
	b.WriteString(m.ta.View())
	return b.String()
}

// steerTurn sends the typed line into the running turn. The host queues it
// for the turn's next model call (App.Submit). A slash command still waits
// for the turn to end, since commands act on the session between turns. One
// that only moves this terminal runs at once.
func (m tuiModel) steerTurn() (tea.Model, tea.Cmd) {
	line := strings.TrimSpace(m.ta.Value())
	if m.link.local(line) {
		m.ta.Reset()
		return m.submit(line)
	}
	if line == "" || strings.HasPrefix(line, "/") {
		return m, nil
	}
	m.ta.Reset()
	m.history = append(m.history, line)
	m.histIdx = len(m.history)
	send := m.sendSteer
	if send == nil {
		send = func(line string) { m.link.send(line) }
	}
	send(line)
	return m, m.out.print(lipgloss.NewStyle().Faint(true).Render("↳ added to the running turn: ") + line)
}

// submit routes a line to a command dispatch or a conversational turn.
// Both run on a goroutine, so the UI is still responsive. The surface
// streams segments back, and the goroutine ends with turnDoneMsg.
func (m tuiModel) submit(line string) (tea.Model, tea.Cmd) {
	// /keys is a terminal-only cheatsheet. Prompt editing is a TUI concern, so
	// it is not a surface-agnostic host command. Print it without a turn.
	if line == "/keys" {
		return m, m.out.print(renderKeyHelp(m.keys))
	}
	if strings.HasPrefix(line, "/") {
		m.running = true
		m.link.run(line)
	} else {
		m.began(m.link.send(line))
	}
	return m, nil
}

// dumpRaw prints the last assistant turn's raw markdown to scrollback, so it can
// be copied as source. Glamour-rendered scrollback copies as bullets with no
// fences. It returns nil (no-op) when there is nothing committed yet. A hint
// points at the notebook surface for the in-place whole-session toggle. Inline
// scrollback is immutable and cannot offer that toggle. Issue 1083.
func (m tuiModel) dumpRaw() tea.Cmd {
	if m.surface == nil {
		return nil
	}
	raw := m.surface.rawDump()
	if raw == "" {
		return nil
	}
	dim := lipgloss.NewStyle().Faint(true)
	header := dim.Render("── raw markdown (last reply · --ui notebook toggles the whole session) ──")
	return m.out.print(header + "\n" + raw)
}

// snippet trims s to one line of at most n runes with an ellipsis, for
// collapsed cell headers.
func snippet(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// recallHistory replaces the input with a previous/next submitted line.
// Returns false when there is nothing to recall in that direction, so the
// key falls through to normal cursor motion.
func (m *tuiModel) recallHistory(dir int) bool {
	if len(m.history) == 0 {
		return false
	}
	// only hijack up/down when the input is a single line (else it's cursor motion)
	if strings.Contains(m.ta.Value(), "\n") {
		return false
	}
	idx := m.histIdx + dir
	if idx < 0 || idx > len(m.history) {
		return false
	}
	m.histIdx = idx
	if idx == len(m.history) {
		m.ta.Reset()
	} else {
		m.ta.SetValue(m.history[idx])
		m.ta.CursorEnd()
	}
	return true
}

// uiMode resolves the --ui flag to a concrete surface. The surfaces are "plain"
// (the scriptable scanner REPL), "tui" (the default inline bubbletea surface),
// and "notebook" (the opt-in alt-screen surface). The default flag value is
// "auto". It picks "tui" when stdout is an interactive terminal and "plain"
// otherwise (pipes / CI).
func uiMode(flag string) string {
	switch flag {
	case "plain", "tui", "notebook":
		return flag
	default:
		fi, err := os.Stdout.Stat()
		if err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			return "tui"
		}
		return "plain"
	}
}

// wantTUI reports whether --ui resolves to an interactive bubbletea surface
// (inline tui or notebook) rather than the plain REPL.
func wantTUI(mode string) bool { return uiMode(mode) != "plain" }

// runTUI starts the inline bubbletea program (no alt-screen). The input
// and the live turn render at the bottom, and finished segments commit to
// the terminal's own scrollback. The surface is wired to the program, so
// host events stream in as the model renders.
func runTUI(l *link, surface *tuiObserver, window int, opts ...tea.ProgramOption) error {
	prog := tea.NewProgram(newTUIModel(l, surface, window), opts...)
	surface.attach(prog)
	return runLinked(l, prog)
}
