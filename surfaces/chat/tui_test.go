package main

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/server"
	"github.com/panyam/mcpkit/testutil"
)

func TestWantTUI(t *testing.T) {
	if !wantTUI("tui") {
		t.Fatal("wantTUI(tui) = false")
	}
	if wantTUI("plain") {
		t.Fatal("wantTUI(plain) = true")
	}
	// auto in `go test` (stdout not a char device) resolves to plain
	if wantTUI("auto") {
		t.Fatal("wantTUI(auto) under test should be false (no TTY)")
	}
}

func modelWithHistory(hist ...string) tuiModel {
	ta := textarea.New()
	ta.SetHeight(3)
	m := tuiModel{ta: ta, history: hist, histIdx: len(hist)}
	return m
}

func TestRecallHistory(t *testing.T) {
	m := modelWithHistory("first", "second")

	if !m.recallHistory(-1) || m.ta.Value() != "second" {
		t.Fatalf("up once = %q, want second", m.ta.Value())
	}
	if !m.recallHistory(-1) || m.ta.Value() != "first" {
		t.Fatalf("up twice = %q, want first", m.ta.Value())
	}
	if m.recallHistory(-1) {
		t.Fatal("up past the oldest should return false")
	}
	if !m.recallHistory(1) || m.ta.Value() != "second" {
		t.Fatalf("down = %q, want second", m.ta.Value())
	}
	// down to the empty draft slot clears the input
	if !m.recallHistory(1) || m.ta.Value() != "" {
		t.Fatalf("down to draft = %q, want empty", m.ta.Value())
	}
}

func TestRecallHistoryEmpty(t *testing.T) {
	m := modelWithHistory()
	if m.recallHistory(-1) {
		t.Fatal("recall with no history should return false (fall through to cursor motion)")
	}
}

func TestIsBoundary(t *testing.T) {
	// the streaming turn + nested sub-agent activity accumulate live; every
	// other event closes a segment
	for _, k := range []host.HostEventKind{host.HostRunnerEvent, host.HostSubAgentEvent} {
		if isBoundary(k) {
			t.Fatalf("kind %v should stream live, not commit", k)
		}
	}
	for _, k := range []host.HostEventKind{
		host.HostTurnDone, host.HostTurnFailed, host.HostCommandResult,
		host.HostSessionChanged, host.HostMessage,
	} {
		if !isBoundary(k) {
			t.Fatalf("kind %v should be a commit boundary", k)
		}
	}
}

func TestUpdateLiveThenCommit(t *testing.T) {
	m := newTUIModel(nil, nil, 0)

	// a live segment goes to the pending region, not scrollback
	next, _ := m.Update(liveMsg("thinking…"))
	m = next.(tuiModel)
	if m.pending != "thinking…" {
		t.Fatalf("pending = %q, want the live segment", m.pending)
	}
	if !strings.Contains(m.View(), "thinking…") {
		t.Fatal("live segment should render in the view")
	}

	// a commit clears pending and emits a Println command (to scrollback)
	next, cmd := m.Update(commitMsg("final answer"))
	m = next.(tuiModel)
	if m.pending != "" {
		t.Fatalf("commit should clear pending, got %q", m.pending)
	}
	if cmd == nil {
		t.Fatal("commit with content should return a Println command")
	}
	if strings.Contains(m.View(), "final answer") {
		t.Fatal("committed text belongs in scrollback, not the managed frame")
	}

	// an empty commit is a no-op (no blank line pushed to scrollback)
	if _, cmd := m.Update(commitMsg("")); cmd != nil {
		t.Fatal("empty commit should not push to scrollback")
	}
}

func TestOverlayOpenRouteDismiss(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	ov := newOverlay("sessions", []overlayItem{
		{Label: "s1", Actions: []overlayAction{{Label: "resume", Line: "/resume s1"}}},
		{Label: "s2", Actions: []overlayAction{{Label: "resume", Line: "/resume s2"}}},
	})

	// opening the overlay renders it in the managed frame and blurs the input
	next, _ := m.Update(openOverlayMsg{ov: ov})
	m = next.(tuiModel)
	if !m.active() {
		t.Fatal("openOverlayMsg should set the overlay as the focused layer")
	}
	if !strings.Contains(m.View(), "sessions") {
		t.Fatal("overlay title should render in the view")
	}

	// keys route to the overlay (down moves the selection), not the textarea
	next, _ = m.Update(kmsg("down"))
	m = next.(tuiModel)
	if got := m.top().(*overlayModel).cursor; got != 1 {
		t.Fatalf("down should move the overlay cursor, got %d", got)
	}

	// esc dismisses and refocuses the input
	next, _ = m.Update(kmsg("esc"))
	m = next.(tuiModel)
	if m.active() {
		t.Fatal("esc should dismiss the overlay")
	}
}

func TestOverlayStackNestedBackNav(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	servers := newOverlay("MCP servers", []overlayItem{{Label: "flights"}})
	next, _ := m.Update(openOverlayMsg{ov: servers})
	m = next.(tuiModel)

	// nest a tools overlay on top of the servers overlay
	tools := newOverlay("tools · flights", []overlayItem{{Label: "search"}})
	next, _ = m.Update(openOverlayMsg{ov: tools})
	m = next.(tuiModel)
	if !strings.Contains(m.View(), "tools · flights") {
		t.Fatal("the pushed (top) overlay should render")
	}

	// esc pops back to the parent overlay, NOT down to the input
	next, _ = m.Update(kmsg("esc"))
	m = next.(tuiModel)
	if !m.active() {
		t.Fatal("esc from a nested overlay should return to the parent, not close the stack")
	}
	if !strings.Contains(m.View(), "MCP servers") {
		t.Fatal("after popping the tools overlay, the servers overlay should be revealed")
	}

	// esc again pops the last overlay, returning to the prompt
	next, _ = m.Update(kmsg("esc"))
	m = next.(tuiModel)
	if m.active() {
		t.Fatal("esc from the last overlay should close to the input")
	}
}

func TestOverlayStackCloseAll(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	next, _ := m.Update(openOverlayMsg{ov: newOverlay("a", nil)})
	m = next.(tuiModel)
	next, _ = m.Update(openOverlayMsg{ov: newOverlay("b", nil)})
	m = next.(tuiModel)

	// a non-overlay action result closes the entire stack at once
	next, _ = m.Update(closeOverlaysMsg{})
	m = next.(tuiModel)
	if m.active() {
		t.Fatal("closeOverlaysMsg should clear the whole dialog stack")
	}
}

func TestUpdateTurnDoneClearsRunning(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	m.running = true
	next, _ := m.Update(turnDoneMsg{})
	if next.(tuiModel).running {
		t.Fatal("turnDoneMsg should clear running")
	}
}

func TestCompleteTab(t *testing.T) {
	ts := httptest.NewServer(testutil.NewTestServer().Handler(server.WithStreamableHTTP(true)))
	defer ts.Close()

	cfg := &host.Config{
		Model:   host.ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Servers: []host.ServerConfig{{ID: "test", URL: ts.URL + "/mcp"}},
		Connections: &host.ConnectionsConfig{
			Active: "local",
			Connections: map[string]host.ConnectionConfig{
				"local": {Type: "lmstudio", Model: "m"},
				"cloud": {Type: "openai", Model: "m", APIKeyEnv: "K"},
			},
		},
	}
	build := func(host.ConnectionConfig) (agent.Provider, error) {
		return chakratest.NewStubProvider(), nil
	}
	app, err := host.NewApp(cfg, nil, strings.NewReader(""), host.WithProviderBuilder(build))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	session, stop := serveInProcess(app)
	defer stop()
	m := newTUIModel(newLink(context.Background(), session, nil), nil, 0)
	completeTab := func() {
		if cmd := m.link.complete(m.ta.Value()); cmd != nil {
			next, _ := m.Update(cmd())
			m = next.(tuiModel)
		}
	}

	// command-name completion: "/prov" -> "/provider "
	m.ta.SetValue("/prov")
	completeTab()
	if m.ta.Value() != "/provider " {
		t.Fatalf("name completion = %q, want '/provider '", m.ta.Value())
	}

	// argument completion: "/provider cl" -> "/provider cloud"
	m.ta.SetValue("/provider cl")
	completeTab()
	if m.ta.Value() != "/provider cloud" {
		t.Fatalf("arg completion = %q, want '/provider cloud'", m.ta.Value())
	}

	// no unique match leaves the input unchanged
	m.ta.SetValue("/provider ")
	completeTab()
	if m.ta.Value() != "/provider " {
		t.Fatalf("ambiguous arg changed input to %q", m.ta.Value())
	}
}

func TestKeyMap_WordNavHasCtrlArrows(t *testing.T) {
	// newTUIModel only stores app/surface; nil is fine for inspecting the
	// configured textarea KeyMap.
	m := newTUIModel(nil, nil, 0)
	fwd := m.ta.KeyMap.WordForward.Keys()
	back := m.ta.KeyMap.WordBackward.Keys()
	if !slices.Contains(fwd, "ctrl+right") {
		t.Fatalf("WordForward keys = %v, want ctrl+right (word nav without Meta)", fwd)
	}
	if !slices.Contains(back, "ctrl+left") {
		t.Fatalf("WordBackward keys = %v, want ctrl+left", back)
	}
	// the Meta bindings must survive the augmentation
	if !slices.Contains(fwd, "alt+f") || !slices.Contains(back, "alt+b") {
		t.Fatalf("alt word-nav bindings dropped: fwd=%v back=%v", fwd, back)
	}
}

func TestRenderKeyHelp_ListsEditingBindings(t *testing.T) {
	h := renderKeyHelp(newAppKeys())
	for _, want := range []string{"ctrl+←", "ctrl+a / e", "ctrl+w", "ctrl+k / u", "Option-as-Meta"} {
		if !strings.Contains(h, want) {
			t.Fatalf("renderKeyHelp() missing %q:\n%s", want, h)
		}
	}
}

// blockingProvider holds a turn open inside the model call until release is
// closed. So a test can observe the UI while RunTurn holds App.turnMu.
type blockingProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingProvider) signalStarted() { p.once.Do(func() { close(p.started) }) }

func (p *blockingProvider) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	p.signalStarted()
	<-p.release
	return nil, errors.New("blocking provider released")
}

func (p *blockingProvider) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	p.signalStarted()
	<-p.release
	return nil, errors.New("blocking provider released")
}

// TestView_DoesNotBlockDuringTurn guards #1074. The view must draw from what the
// model already has, and never ask the session.
func TestView_DoesNotBlockDuringTurn(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	cfg := &host.Config{
		Model: host.ModelConfig{BaseURL: "http://unused", Model: "stub"},
		Connections: &host.ConnectionsConfig{
			Active:      "local",
			Connections: map[string]host.ConnectionConfig{"local": {Type: "lmstudio", Model: "m"}},
		},
	}
	build := func(host.ConnectionConfig) (agent.Provider, error) { return prov, nil }
	app, err := host.NewApp(cfg, io.Discard, strings.NewReader(""), host.WithProviderBuilder(build))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	session, stop := serveInProcess(app)
	defer stop()
	m := newTUIModel(newLink(context.Background(), session, nil), nil, 0)

	turnDone := make(chan struct{})
	go func() { _ = app.RunTurn(context.Background(), "hi"); close(turnDone) }()
	<-prov.started // the turn now holds turnMu inside the provider

	rendered := make(chan string, 1)
	go func() { rendered <- m.View() }()
	select {
	case <-rendered: // View returned while the turn is in flight — the fix holds
	case <-time.After(2 * time.Second):
		close(prov.release)
		t.Fatal("View() blocked during a turn")
	}

	close(prov.release)
	<-turnDone
}

// stubMD marks a span. Then a test can see which blocks took the glamour path
// (prose) and which passed through verbatim (tool/thinking meta lines).
func stubMD(s string) string { return "MD{" + s + "}" }

// tuiCommit drives the observer through a turn and returns the committed
// segment. That segment is the string for tea.Println at the boundary.
func tuiCommit(obs *tuiObserver, evs ...host.HostEvent) string {
	var commit string
	for _, ev := range evs {
		for _, m := range obs.fold(ev) {
			if c, ok := m.(commitMsg); ok {
				commit = string(c)
			}
		}
	}
	return commit
}

func TestTUIObserver_GlamoursProseKeepsToolLinesVerbatim(t *testing.T) {
	obs := newTUIObserver(true)
	obs.renderMD = stubMD

	commit := tuiCommit(obs,
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "before **tool**"}),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "after"}),
		turnDoneEv(),
	)

	// both prose runs went through glamour...
	if !strings.Contains(commit, "MD{before **tool**}") {
		t.Fatalf("prose-before-tool not glamoured:\n%s", commit)
	}
	if !strings.Contains(commit, "MD{after}") {
		t.Fatalf("prose-after-tool not glamoured:\n%s", commit)
	}
	// ...but the tool lines passed through verbatim (not wrapped in MD{})
	if !strings.Contains(commit, "greet") {
		t.Fatalf("tool line dropped from commit:\n%s", commit)
	}
	if strings.Contains(commit, "MD{⚙") || strings.Contains(commit, "MD{  ✓") {
		t.Fatalf("tool line was glamoured (should be verbatim):\n%s", commit)
	}
}

func TestTUIObserver_RawDumpIsProseOnly(t *testing.T) {
	obs := newTUIObserver(true)
	obs.renderMD = stubMD
	if obs.rawDump() != "" {
		t.Fatal("rawDump should be empty before any turn is committed")
	}

	_ = tuiCommit(obs,
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "- item one"}),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "- item two"}),
		turnDoneEv(),
	)
	raw := obs.rawDump()
	if !strings.Contains(raw, "- item one") || !strings.Contains(raw, "- item two") {
		t.Fatalf("rawDump should carry both raw prose runs: %q", raw)
	}
	if strings.Contains(raw, "MD{") {
		t.Fatalf("rawDump must be raw markdown, not glamoured: %q", raw)
	}
	if strings.Contains(raw, "greet") {
		t.Fatalf("rawDump must exclude tool/meta lines: %q", raw)
	}
}

func TestTUIModel_CtrlORawDump(t *testing.T) {
	obs := newTUIObserver(true)
	obs.renderMD = stubMD
	m := newTUIModel(nil, obs, 0)

	// no committed turn yet → ctrl+o is a no-op
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlO}); cmd != nil {
		t.Fatal("ctrl+o with nothing committed should be a no-op")
	}
	// after a turn commits, ctrl+o returns a Println command (the raw dump)
	_ = tuiCommit(obs,
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "hello"}),
		turnDoneEv(),
	)
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlO}); cmd == nil {
		t.Fatal("ctrl+o after a committed turn should return a Println command")
	}
}

func TestTUIObserver_TextOnlyTurnIsGlamoured(t *testing.T) {
	obs := newTUIObserver(true)
	obs.renderMD = stubMD
	commit := tuiCommit(obs,
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "# Title"}),
		turnDoneEv(),
	)
	if !strings.Contains(commit, "MD{# Title}") {
		t.Fatalf("plain-prose turn not glamoured at commit:\n%s", commit)
	}
}

func TestKeyMap_CtrlRightMovesByWord(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	m.ta.SetValue("one two three")
	m.ta.CursorStart()
	if col := m.ta.LineInfo().ColumnOffset; col != 0 {
		t.Fatalf("cursor not at start: %d", col)
	}
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlRight})
	after := nm.(tuiModel).ta.LineInfo().ColumnOffset
	if after < 3 {
		t.Fatalf("ctrl+right did not advance past the first word: col=%d", after)
	}
}

func TestEnterDuringATurnSteersIt(t *testing.T) {
	m := newTUIModel(nil, nil, 0)
	m.running = true
	var sent []string
	m.sendSteer = func(line string) { sent = append(sent, line) }

	m.ta.SetValue("also check Mean")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tuiModel)
	if len(sent) != 1 || sent[0] != "also check Mean" || cmd == nil || m.ta.Value() != "" || !m.running {
		t.Fatalf("sent %q, cmd %v, input %q, running %v", sent, cmd != nil, m.ta.Value(), m.running)
	}

	m.ta.SetValue("/tools")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(sent) != 1 || next.(tuiModel).ta.Value() != "/tools" {
		t.Error("a slash command was sent into the running turn")
	}
}

// A stopped reply leaves the live region and the committed turn. What an
// earlier step wrote stays, and so does a tool line between two pieces.
func TestTUIObserver_WithdrawnReplyIsTakenBack(t *testing.T) {
	obs := newTUIObserver(false)
	obs.renderMD = stubMD
	text := func(step int, s string) host.HostEvent {
		return runnerEv(agent.Event{Kind: agent.EventTextDelta, Step: step, Text: s})
	}
	thinking := func(k agent.EventKind, s string) host.HostEvent {
		return runnerEv(agent.Event{Kind: k, Step: 2, Text: s})
	}
	var live string
	for _, ev := range []host.HostEvent{
		text(1, "let me look"),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, Step: 1, ToolCall: &agent.ToolCall{Name: "greet"}}),
		text(2, "stuck one"),
		thinking(agent.EventThinkingBegin, ""), thinking(agent.EventThinkingDelta, "hmm"), thinking(agent.EventThinkingEnd, ""),
		text(2, "stuck two"),
		runnerEv(agent.Event{Kind: agent.EventTextWithdrawn, Step: 2, Reason: "it got caught"}),
	} {
		for _, m := range obs.fold(ev) {
			if l, ok := m.(liveMsg); ok {
				live = string(l)
			}
		}
	}
	commit := tuiCommit(obs, text(3, "found it"), turnDoneEv())
	for name, got := range map[string]string{"live": live, "commit": commit} {
		if strings.Contains(got, "stuck") {
			t.Errorf("%s still shows the stopped reply:\n%s", name, got)
		}
		for _, want := range []string{"let me look", "greet", "hmm", "reply withdrawn: it got caught"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lost %q:\n%s", name, want, got)
			}
		}
	}
	if !strings.Contains(commit, "MD{found it}") || strings.Contains(obs.rawDump(), "stuck") {
		t.Errorf("commit:\n%s\nraw:\n%s", commit, obs.rawDump())
	}
}

func TestTUIObserver_ReplyCutShortKeepsWhatItSaid(t *testing.T) {
	obs := newTUIObserver(false)
	obs.renderMD = stubMD
	commit := tuiCommit(obs,
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Step: 1, Text: "Let me look. "}),
		runnerEv(agent.Event{Kind: agent.EventTextWithdrawn, Step: 1, Reason: "nobody approved it", Text: "Let me look. "}),
		turnDoneEv())
	if !strings.Contains(commit, "MD{Let me look. }") || !strings.Contains(commit, "reply cut short: nobody approved it") {
		t.Errorf("commit:\n%s", commit)
	}
}
