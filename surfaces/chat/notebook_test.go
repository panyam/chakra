package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

func TestNotebook_WrapsWideLinesToViewport(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 30, Height: 20})
	// long prose (wraps on spaces) plus an unbreakable token (must hard-break)
	long := strings.Repeat("word ", 40) + strings.Repeat("x", 80)
	m = send(m, nbCellMsg{label: "error", body: long})

	for _, line := range strings.Split(m.renderCells(), "\n") {
		if w := ansi.StringWidth(line); w > 30 {
			t.Fatalf("line exceeds the viewport width 30 (got %d): %q", w, line)
		}
	}
}

func send(m notebookModel, msg tea.Msg) notebookModel {
	nm, _ := m.Update(msg)
	return nm.(notebookModel)
}

func TestNBLabelFor(t *testing.T) {
	cases := map[host.HostEventKind]string{
		host.HostTurnDone:      "assistant",
		host.HostTurnFailed:    "error",
		host.HostCommandResult: "command",
		host.HostSkillsLoaded:  "info",
	}
	for k, want := range cases {
		if got := nbLabelFor(k); got != want {
			t.Errorf("nbLabelFor(%v) = %q, want %q", k, got, want)
		}
	}
}

func TestNotebook_CellAppendedAndRendered(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, nbCellMsg{label: "assistant", body: "hi\nthere"})
	if len(m.cells) != 1 {
		t.Fatalf("cells = %d, want 1", len(m.cells))
	}
	out := m.renderCells()
	if !strings.Contains(out, "▾ assistant") {
		t.Fatalf("expanded header missing:\n%s", out)
	}
	if !strings.Contains(out, "  hi") || !strings.Contains(out, "  there") {
		t.Fatalf("body not indented:\n%s", out)
	}
}

func TestNotebook_CtrlOTogglesRawMarkdown(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})
	m = send(m, nbCellMsg{label: "assistant", body: "- raw item", rendered: "• styled item"})

	// default: rich (glamour-rendered) body
	if out := m.renderCells(); !strings.Contains(out, "• styled item") || strings.Contains(out, "- raw item") {
		t.Fatalf("default should render rich:\n%s", out)
	}
	// ctrl+o toggles to raw markdown in place
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlO})
	if out := m.renderCells(); !strings.Contains(out, "- raw item") || strings.Contains(out, "• styled item") {
		t.Fatalf("after ctrl+o should show raw:\n%s", out)
	}
	if !strings.Contains(m.statusBar(), "RAW") {
		t.Fatal("raw mode should show a RAW indicator in the status bar")
	}
	// ctrl+o again flips back to rich
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlO})
	if out := m.renderCells(); !strings.Contains(out, "• styled item") {
		t.Fatalf("second ctrl+o should return to rich:\n%s", out)
	}
}

func TestNotebook_RenderedBodyDisplayedRawUsedForSnippet(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})
	m = send(m, nbCellMsg{label: "assistant", body: "raw text", rendered: "STYLED text"})

	out := m.renderCells()
	if !strings.Contains(out, "STYLED text") || strings.Contains(out, "raw text") {
		t.Fatalf("expanded cell should show rendered body, not raw:\n%s", out)
	}
	// collapsed snippet comes from the raw body (folding/snippet read plainly)
	m.cells[0].collapsed = true
	if snip := m.renderCells(); !strings.Contains(snip, "· raw text") {
		t.Fatalf("collapsed snippet should use raw body:\n%s", snip)
	}
}

// TestNotebook_NavSelectionHasGlyphCursor pins E3 (issue 1063). A leading glyph
// cursor marks the nav selection, not Reverse video alone. So the selection is
// still visible when color/attributes are stripped (NO_COLOR / dumb terminal).
// The cursor is inside the reverse-styled span. Asserting that the glyph is
// present also proves the glyph survives when the style is a no-op.
func TestNotebook_NavSelectionHasGlyphCursor(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, nbCellMsg{label: "assistant", body: "one"})
	m = send(m, nbCellMsg{label: "assistant", body: "two"})

	before := m.renderCells()
	if strings.Contains(before, "▌") {
		t.Fatalf("insert mode should carry no selection cursor:\n%s", before)
	}

	m = send(m, tea.KeyMsg{Type: tea.KeyEsc}) // enter nav on the last cell
	out := m.renderCells()
	if !strings.Contains(out, "▌") {
		t.Fatalf("nav selection missing glyph cursor:\n%s", out)
	}
}

func TestNotebook_FoldToggleInNav(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, nbCellMsg{label: "assistant", body: "long answer here"})
	// Esc enters nav mode selecting the last cell.
	m = send(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.nav || m.sel != 0 {
		t.Fatalf("esc did not enter nav on last cell: nav=%v sel=%d", m.nav, m.sel)
	}
	// space folds the selected cell.
	m = send(m, tea.KeyMsg{Type: tea.KeySpace})
	if !m.cells[0].collapsed {
		t.Fatal("space did not collapse the selected cell")
	}
	out := m.renderCells()
	if !strings.Contains(out, "▸ assistant · long answer here") {
		t.Fatalf("collapsed header/snippet wrong:\n%s", out)
	}
	// esc/i returns to insert.
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if m.nav {
		t.Fatal("i did not return to insert mode")
	}
}

func TestNotebook_KeysCommandAddsInfoCell(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	nm, _ := m.submit("/keys")
	m = nm.(notebookModel)
	if len(m.cells) != 1 || m.cells[0].label != "info" {
		t.Fatalf("/keys did not add an info cell: %+v", m.cells)
	}
	if !strings.Contains(m.cells[0].body, "ctrl+w") {
		t.Fatalf("/keys cell body is not the cheatsheet:\n%s", m.cells[0].body)
	}
}

func TestNotebook_LiveRendersAtBottom(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, nbLiveMsg("streaming answer"))
	out := m.renderCells()
	if !strings.Contains(out, "▾ assistant") || !strings.Contains(out, "  streaming answer") {
		t.Fatalf("live turn not rendered:\n%s", out)
	}
}

func TestUIMode(t *testing.T) {
	for flag, want := range map[string]string{"plain": "plain", "tui": "tui", "notebook": "notebook"} {
		if got := uiMode(flag); got != want {
			t.Errorf("uiMode(%q) = %q, want %q", flag, got, want)
		}
	}
	// auto under test (stdout not a char device) resolves to plain
	if got := uiMode("auto"); got != "plain" {
		t.Errorf("uiMode(auto) under test = %q, want plain", got)
	}
}

func TestNotebook_EnterSubmitsAndViewRenders(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 80, Height: 24}) // sets ready + viewport size
	m.ta.SetValue("/keys")
	m = send(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.cells) != 1 || m.cells[0].label != "info" {
		t.Fatalf("Enter did not submit /keys into a cell: %+v", m.cells)
	}
	if !strings.Contains(m.View(), "delete previous word") {
		t.Fatalf("submitted cheatsheet not visible in View():\n%s", m.View())
	}
}

func TestNotebook_UpArrowScrollsWhenNoHistory(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 60, Height: 8}) // small viewport (~4 rows)
	// add enough content to overflow the viewport
	for i := 0; i < 6; i++ {
		m = send(m, nbCellMsg{label: "assistant", body: "line one\nline two\nline three"})
	}
	if !m.atBottom {
		t.Fatal("should auto-follow to bottom after new cells")
	}
	// up-arrow with no history scrolls the transcript up (off the bottom)
	m = send(m, tea.KeyMsg{Type: tea.KeyUp})
	if m.atBottom {
		t.Fatal("up-arrow did not scroll the transcript (still at bottom)")
	}
}

func TestNotebook_RuleBetweenCells(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})
	m = send(m, nbCellMsg{label: "you", body: "hi"})
	if strings.Contains(m.renderCells(), "─") {
		t.Fatal("a single cell should have no delimiter")
	}
	m = send(m, nbCellMsg{label: "assistant", body: "hello"})
	if !strings.Contains(m.renderCells(), "─") {
		t.Fatalf("two cells should have a delimiter between them:\n%s", m.renderCells())
	}
}

func TestPromptArea_NewlineOffEnter(t *testing.T) {
	keys := newPromptArea().KeyMap.InsertNewline.Keys()
	if !slices.Contains(keys, "ctrl+j") {
		t.Fatalf("InsertNewline keys = %v, want ctrl+j", keys)
	}
	if slices.Contains(keys, "enter") {
		t.Fatalf("InsertNewline still on enter (would break submit): %v", keys)
	}
}

func TestNotebook_CtrlJInsertsNewline(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})
	m.ta.SetValue("abc")
	m.ta.CursorEnd()
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	if !strings.Contains(m.ta.Value(), "\n") {
		t.Fatalf("ctrl+j did not insert a newline: %q", m.ta.Value())
	}
}

func TestNotebook_UpMovesWithinPromptFirst(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})
	m.ta.SetValue("line1\nline2")
	m.ta.CursorEnd()
	if m.ta.Line() != 1 {
		t.Fatalf("setup: cursor row = %d, want 1", m.ta.Line())
	}
	m = send(m, tea.KeyMsg{Type: tea.KeyUp}) // moves within prompt, not history/scroll
	if m.ta.Line() != 0 {
		t.Fatalf("up did not move the cursor up within the prompt: row = %d", m.ta.Line())
	}
}

func TestNotebook_PromptAutoGrowsAndClamps(t *testing.T) {
	m := newNotebookModel(nil, nil, 4, 0) // maxLines = 4
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 30})
	if h := m.ta.Height(); h != 1 {
		t.Fatalf("empty prompt height = %d, want 1", h)
	}
	// add newlines with ctrl+j; the box grows with line count
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	if h := m.ta.Height(); h != 3 {
		t.Fatalf("after 2 newlines height = %d, want 3", h)
	}
	// grow past the cap — clamps at maxLines
	for i := 0; i < 10; i++ {
		m = send(m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	}
	if h := m.ta.Height(); h != 4 {
		t.Fatalf("height should clamp at maxLines=4, got %d", h)
	}
	// clearing shrinks it back
	m.ta.SetValue("")
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if h := m.ta.Height(); h != 1 {
		t.Fatalf("after clearing, height = %d, want 1", h)
	}
}

func TestNotebook_FirstPromptLineStaysVisible(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 30})
	typ := func(s string) { m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
	nl := func() { m = send(m, tea.KeyMsg{Type: tea.KeyCtrlJ}) }
	typ("FIRSTLINE")
	nl()
	typ("second")
	nl()
	typ("third")
	// within the maxLines budget, the first line must not have scrolled off
	if !strings.Contains(m.ta.View(), "FIRSTLINE") {
		t.Fatalf("first prompt line scrolled off within budget:\n%s", m.ta.View())
	}
}

func nbCollectCells(evs ...host.HostEvent) []nbCell {
	obs := newNBObserver(true)
	var cells []nbCell
	for _, ev := range evs {
		for _, m := range obs.render(ev) {
			if c, ok := m.(nbCellMsg); ok {
				cells = append(cells, nbCell(c))
			}
		}
	}
	return cells
}

func runnerEv(e agent.Event) host.HostEvent {
	return host.HostEvent{Kind: host.HostRunnerEvent, RunnerEvent: e}
}

// TestNBObserver_SubAgentNestsInDelegationCell pins the B4 gutter/flat choice.
// The activity of a sub-agent accumulates into the open ⚙ delegation tool cell
// rather than spawning its own info cells.
func TestNBObserver_SubAgentNestsInDelegationCell(t *testing.T) {
	subEv := func(e agent.Event) host.HostEvent {
		return host.HostEvent{Kind: host.HostSubAgentEvent, SubAgent: agent.SubAgentEvent{Scope: "research", Depth: 1, Event: e}}
	}
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "research"}}),
		subEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "grep"}}),
		subEv(agent.Event{Kind: agent.EventTurnEnd, Result: &agent.TurnResult{Text: "found 3"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "research"}}),
		turnDoneEv(),
	)
	var tool *nbCell
	for i := range cells {
		if strings.HasPrefix(cells[i].label, "⚙") {
			tool = &cells[i]
		}
	}
	if tool == nil {
		t.Fatalf("no ⚙ delegation cell, got %+v", cells)
	}
	if !strings.Contains(tool.body, "[research] · grep") || !strings.Contains(tool.body, "[research] → found 3") {
		t.Fatalf("sub-agent activity did not nest in the delegation cell:\n%q", tool.body)
	}
	// and it did NOT leak into standalone info cells
	for _, c := range cells {
		if c.label == "info" && strings.Contains(c.body, "[research]") {
			t.Fatalf("sub-agent line leaked into a separate info cell: %+v", c)
		}
	}
}

func turnDoneEv() host.HostEvent {
	return host.HostEvent{Kind: host.HostTurnDone, Result: &agent.TurnResult{Steps: 1}}
}

func TestNBObserver_ThinkingIsSeparateVerbatimCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventThinkingBegin}),
		runnerEv(agent.Event{Kind: agent.EventThinkingDelta, Text: "pondering"}),
		runnerEv(agent.Event{Kind: agent.EventThinkingEnd}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "the answer"}),
		turnDoneEv(),
	)
	var thinking, assistant *nbCell
	for i := range cells {
		switch cells[i].label {
		case "thinking":
			thinking = &cells[i]
		case "assistant":
			assistant = &cells[i]
		}
	}
	if thinking == nil {
		t.Fatalf("expected a separate 'thinking' cell, got %+v", cells)
	}
	if !strings.Contains(thinking.body, "pondering") {
		t.Fatalf("thinking cell should carry the reasoning verbatim: %q", thinking.body)
	}
	if thinking.rendered != "" {
		t.Fatalf("thinking cell must be verbatim (never glamoured): %q", thinking.rendered)
	}
	if assistant == nil {
		t.Fatalf("expected an assistant cell, got %+v", cells)
	}
	// the bug was reasoning (dim ANSI) leaking into the glamoured prose. There
	// glamour would garble the escape codes into literal "[2m" text
	if strings.Contains(assistant.body, "pondering") || strings.Contains(assistant.rendered, "pondering") {
		t.Fatalf("thinking leaked into the assistant cell: body=%q rendered=%q", assistant.body, assistant.rendered)
	}
}

func TestNotebook_LiveRendersCoalesced(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 20})

	// the first live update schedules a flush tick and does NOT render yet
	nm, cmd := m.Update(nbLiveMsg("streaming one"))
	m = nm.(notebookModel)
	if !m.liveScheduled || cmd == nil {
		t.Fatal("first live update should schedule a flush tick")
	}
	if strings.Contains(m.vp.View(), "streaming one") {
		t.Fatalf("live text should not render before the flush tick:\n%s", m.vp.View())
	}

	// a second update while a flush is pending coalesces (no second tick)
	nm, cmd2 := m.Update(nbLiveMsg("streaming two"))
	m = nm.(notebookModel)
	if cmd2 != nil {
		t.Fatal("a coalesced live update should not schedule another tick")
	}

	// the flush renders the latest text and clears the pending schedule
	m = send(m, liveFlushMsg{})
	if m.liveScheduled {
		t.Fatal("flush should clear the pending schedule")
	}
	if !strings.Contains(m.vp.View(), "streaming two") {
		t.Fatalf("flush should render the latest live text:\n%s", m.vp.View())
	}
}

// The screen shows the last drawing until something changes the viewport.
func TestNotebook_DrawsTheViewportOnlyWhenItChanges(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 60, Height: 8})
	for i := range 6 {
		m = send(m, nbCellMsg{label: "assistant", body: fmt.Sprintf("one\ntwo\nanswer-%d", i)})
	}
	m = send(m, liveFlushMsg{})
	const mark = "the last drawing"
	for _, c := range []struct {
		name  string
		msg   tea.Msg
		draws bool
	}{
		{"a turn starts", turnBeganMsg{id: "t"}, false},
		{"a turn ends", turnDoneMsg{id: "t"}, false},
		{"the status changes", statusMsg{model: "m"}, false},
		{"the usage changes", usageMsg{in: 1}, false},
		{"a cell arrives", nbCellMsg{label: "info", body: "new"}, true},
		{"the mouse scrolls", tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress}, true},
		{"the window narrows", tea.WindowSizeMsg{Width: 40, Height: 8}, true},
		{"the window gets taller", tea.WindowSizeMsg{Width: 60, Height: 12}, true},
	} {
		before := m
		before.drawn = mark
		after := send(before, c.msg)
		if drew := !strings.Contains(after.View(), mark); drew != c.draws {
			t.Errorf("%s: drew the viewport again = %v, want %v", c.name, drew, c.draws)
		}
		if c.draws && !strings.Contains(after.View(), after.vp.View()) {
			t.Errorf("%s: the screen doesn't show the viewport", c.name)
		}
	}
}

// Joining a session replays its turns at once. The first one shows right away,
// and the rest share one redraw.
func TestNotebook_ReplayedTurnsShareARedraw(t *testing.T) {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 60, Height: 12})
	start := m.revision
	for i := range 50 {
		id := fmt.Sprint(i)
		m = send(m, turnBeganMsg{id: id})
		m = send(m, userInputMsg{text: "question-" + id})
		m = send(m, nbLiveMsg("answer-"+id))
		m = send(m, nbCellMsg{label: "assistant", body: "answer-" + id})
		m = send(m, turnDoneMsg{id: id})
		if i == 0 && !strings.Contains(m.View(), "question-0") {
			t.Error("the first message waits for the tick")
		}
	}
	m = send(m, liveFlushMsg{})
	if n := m.revision - start; n != 2 {
		t.Errorf("50 turns took %d redraws, want 2", n)
	}
	if !strings.Contains(m.View(), "answer-49") {
		t.Errorf("the last answer isn't on the screen:\n%s", m.View())
	}
}

// aheadOfTheScreen has a turn that ended, with an answer not drawn yet.
func aheadOfTheScreen() notebookModel {
	m := newNotebookModel(nil, nil, 20, 0)
	m = send(m, tea.WindowSizeMsg{Width: 60, Height: 8})
	m = send(m, turnBeganMsg{id: "t"})
	m = send(m, userInputMsg{text: "question"})
	m = send(m, nbCellMsg{label: "assistant", body: "one\ntwo\nthree\nfour\nfive\nsix\nthe answer"})
	return send(m, turnDoneMsg{id: "t"})
}

func TestNotebook_ATurnEndsOnScreenWithItsLastWords(t *testing.T) {
	m := aheadOfTheScreen()
	if out := m.View(); !strings.Contains(out, "working…") || strings.Contains(out, "the answer") {
		t.Errorf("before the redraw the turn should still show as running:\n%s", out)
	}
	m = send(m, liveFlushMsg{})
	if out := m.View(); strings.Contains(out, "working…") || !strings.Contains(out, "the answer") {
		t.Errorf("after the redraw the turn should show as done:\n%s", out)
	}
}

// A key or the mouse acts on everything that arrived, drawn or not.
func TestNotebook_InputCatchesUpFirst(t *testing.T) {
	for name, msg := range map[string]tea.Msg{
		"key":   tea.KeyMsg{Type: tea.KeyUp},
		"mouse": tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress},
	} {
		m := send(aheadOfTheScreen(), msg)
		if m.running || m.stale {
			t.Errorf("%s: running=%v stale=%v, want both false", name, m.running, m.stale)
		}
		if m.atBottom {
			t.Errorf("%s: didn't scroll up from the new answer", name)
		}
	}
}

func TestNotebook_ARefusalAfterTheTurnEndedSaysNothing(t *testing.T) {
	m := send(aheadOfTheScreen(), turnRefusedMsg{id: "t", err: errors.New("late")})
	for _, c := range m.cells {
		if c.label == "error" {
			t.Errorf("an ended turn reported %q", c.body)
		}
	}
}

func TestNBObserver_ToolBecomesOwnCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "greeting you"}),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "all done"}),
		turnDoneEv(),
	)
	if len(cells) != 3 {
		t.Fatalf("want 3 cells (text / tool / text), got %d: %+v", len(cells), cells)
	}
	if cells[0].label != "assistant" || !strings.Contains(cells[0].body, "greeting you") {
		t.Fatalf("cell 0 = %+v, want assistant text-before-tool", cells[0])
	}
	if cells[1].label != "⚙ greet" || !strings.Contains(cells[1].body, "greet") {
		t.Fatalf("cell 1 = %+v, want its own ⚙ greet cell", cells[1])
	}
	if cells[2].label != "assistant" || !strings.Contains(cells[2].body, "all done") {
		t.Fatalf("cell 2 = %+v, want trailing assistant cell", cells[2])
	}
}

func TestNBObserver_AssistantCellsGlamouredToolCellsVerbatim(t *testing.T) {
	obs := newNBObserver(true)
	obs.renderMD = func(s string) string { return "MD{" + s + "}" }
	var cells []nbCell
	for _, ev := range []host.HostEvent{
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "hello"}),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "greet"}}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "all done"}),
		turnDoneEv(),
	} {
		for _, m := range obs.render(ev) {
			if c, ok := m.(nbCellMsg); ok {
				cells = append(cells, nbCell(c))
			}
		}
	}
	if len(cells) != 3 {
		t.Fatalf("want text / tool / text cells, got %d: %+v", len(cells), cells)
	}
	// the pre-tool assistant cell is pure prose, glamoured, raw body preserved
	if cells[0].label != "assistant" || cells[0].rendered != "MD{hello}" || cells[0].body != "hello" {
		t.Fatalf("pre-tool assistant cell wrong: %+v", cells[0])
	}
	// the tool cell is passed through verbatim
	if !strings.HasPrefix(cells[1].label, "⚙") || cells[1].rendered != "" {
		t.Fatalf("tool cell should not be glamoured: %+v", cells[1])
	}
	// the turn-final assistant cell glamours the prose but keeps the dim footer
	// (which carries ANSI) out of the glamour input
	if cells[2].label != "assistant" || !strings.Contains(cells[2].rendered, "MD{all done}") {
		t.Fatalf("turn-final assistant cell not glamoured: %+v", cells[2])
	}
	if strings.Contains(cells[2].rendered, "MD{all done\n") || strings.Contains(cells[2].rendered, "step(s)}") {
		t.Fatalf("footer leaked into the glamour input: %q", cells[2].rendered)
	}
}

func TestNBObserver_TextOnlyTurnIsOneCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "just a plain answer"}),
		turnDoneEv(),
	)
	if len(cells) != 1 || cells[0].label != "assistant" {
		t.Fatalf("text-only turn should be one assistant cell, got %+v", cells)
	}
}

func TestNBObserver_ParallelToolsGroupIntoOneCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "A"}}),
		runnerEv(agent.Event{Kind: agent.EventToolBegin, ToolCall: &agent.ToolCall{Name: "B"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "A"}}),
		runnerEv(agent.Event{Kind: agent.EventToolEnd, ToolCall: &agent.ToolCall{Name: "B"}}),
		turnDoneEv(),
	)
	var tool *nbCell
	for i := range cells {
		if strings.HasPrefix(cells[i].label, "⚙") {
			tool = &cells[i]
		}
	}
	if tool == nil || tool.label != "⚙ tools" {
		t.Fatalf("parallel tools should be one '⚙ tools' cell, got %+v", cells)
	}
	if !strings.Contains(tool.body, "A") || !strings.Contains(tool.body, "B") {
		t.Fatalf("batch cell should contain both tools: %q", tool.body)
	}
}

func TestNotebookEnterDuringATurnSteersIt(t *testing.T) {
	m := newNotebookModel(nil, nil, 5, 0)
	m.running = true
	var sent []string
	m.sendSteer = func(line string) { sent = append(sent, line) }
	m.ta.SetValue("also check Mean")
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(notebookModel)
	if len(sent) != 1 || sent[0] != "also check Mean" || !m.running {
		t.Fatalf("sent %q, running %v", sent, m.running)
	}
	if last := m.cells[len(m.cells)-1]; last.body != "also check Mean" || !strings.Contains(last.label, "running turn") {
		t.Errorf("last cell = %+v", last)
	}
}

// An unrouted step adds no cell and doesn't split the prose around it (#262).
func TestNBObserver_UnnamedStepAddsNoCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "first look"}),
		runnerEv(agent.Event{Kind: agent.EventStep, Step: 1, Usage: &agent.Usage{InputTokens: 5}}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: " and the answer"}),
		turnDoneEv(),
	)
	var assistant []string
	for _, c := range cells {
		if c.label == "step" {
			t.Fatalf("unnamed step made a cell: %+v", cells)
		}
		if c.label == "assistant" {
			assistant = append(assistant, c.body)
		}
	}
	if len(assistant) != 1 || !strings.Contains(assistant[0], "first look and the answer") {
		t.Fatalf("want one assistant cell with the whole prose, got %q", assistant)
	}
}

// A routed step's line is its own collapsed verbatim cell, so the dim ANSI
// never reaches the glamoured prose before it (#215).
func TestNBObserver_StepLineIsCollapsedVerbatimCell(t *testing.T) {
	cells := nbCollectCells(
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "first look"}),
		runnerEv(agent.Event{Kind: agent.EventStep, Step: 1, Model: "mini"}),
		runnerEv(agent.Event{Kind: agent.EventTextDelta, Text: "the answer"}),
		turnDoneEv(),
	)
	var step *nbCell
	for i := range cells {
		if cells[i].label == "step" {
			step = &cells[i]
		}
		if cells[i].label == "assistant" && strings.Contains(cells[i].body, "step 1") {
			t.Fatalf("step line leaked into an assistant cell: %q", cells[i].body)
		}
	}
	if step == nil || !strings.Contains(step.body, "↳ step 1 on mini") || step.rendered != "" || !step.collapsed {
		t.Fatalf("want a collapsed verbatim step cell, got %+v in %+v", step, cells)
	}
	if cells[0].label != "assistant" || !strings.Contains(cells[0].body, "first look") {
		t.Fatalf("the prose before the step should close as its own cell first, got %+v", cells)
	}
}
