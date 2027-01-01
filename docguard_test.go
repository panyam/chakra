package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panyam/mcpkit/core"
)

// sheet is a shared document: named cells, and a tool that sets one.
type sheet struct {
	mu      sync.Mutex
	cells   map[string]string
	changes []DocChange
	// beforeWrite runs once, just before the tool takes the lock.
	beforeWrite func()
	// slow is how long the tool takes before it writes.
	slow time.Duration
	// moving makes every write find the sheet at another version.
	moving bool
	writes int
}

func newSheet() *sheet { return &sheet{cells: map[string]string{}} }

func (s *sheet) version() string { return fmt.Sprintf("v%d", len(s.changes)) }

func (s *sheet) set(by, cell, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.write(by, cell, text)
}

func (s *sheet) write(by, cell, text string) {
	s.cells[cell] = text
	s.changes = append(s.changes, DocChange{By: by, Touched: []string{cell}, Text: cell + " = " + text})
}

func (s *sheet) ChangesSince(_ context.Context, version string) (string, []DocChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range len(s.changes) + 1 {
		if version == fmt.Sprintf("v%d", i) {
			return s.version(), append([]DocChange(nil), s.changes[i:]...), nil
		}
	}
	return "", nil, ErrUnknownDocVersion
}

func (s *sheet) guarded(t *testing.T) *DocGuard {
	t.Helper()
	src := NewFuncSource()
	if err := src.AddToolFunc(core.ToolDef{Name: "peek"}, func(context.Context, map[string]any) (*core.ToolResult, error) {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "peeked"}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := src.AddToolFunc(core.ToolDef{Name: "set"}, func(_ context.Context, args map[string]any) (*core.ToolResult, error) {
		if f := s.beforeWrite; f != nil {
			s.beforeWrite = nil
			f()
		}
		time.Sleep(s.slow)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.moving || args["base_version"] != s.version() {
			return nil, fmt.Errorf("set: %w", ErrDocMoved)
		}
		s.writes++
		s.write(DocAuthorAgent, args["cell"].(string), args["text"].(string))
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "set"}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return NewDocGuard(src, DocGuardConfig{Doc: s, Touches: func(tool string, args map[string]any) ([]string, bool) {
		cell, _ := args["cell"].(string)
		return []string{cell}, tool == "set"
	}})
}

// setCell is the agent's edit. It returns what the model reads, and whether
// the guard held the edit back.
func setCell(t *testing.T, g *DocGuard, base, cell, text string) (string, bool) {
	t.Helper()
	res, err := g.Call(context.Background(), "set", map[string]any{"base_version": base, "cell": cell, "text": text})
	if fr, ok := err.(*FreeResultError); ok {
		return fr.Text, true
	}
	if err != nil {
		t.Fatal(err)
	}
	read, _ := toolResultContent(res)
	return read, false
}

func TestDocGuard(t *testing.T) {
	for _, tc := range []struct {
		name string
		user string // the cell the user set after v0
		cell string // the cell the agent sets
		held bool
		want []string
	}{
		{"nobody else changed it", "", "a", false, []string{"set", "version: v1"}},
		{"the user changed something else", "b", "a", false, []string{"user: b = theirs", "version: v2"}},
		{"the user changed the same thing", "a", "a", true, []string{"Not done", "user: a = theirs", "version: v1"}},
		{"the user changed what holds it", "a", "a.size", true, []string{"Not done"}},
		{"the user changed part of it", "a.size", "a", true, []string{"Not done"}},
		{"a name that only starts the same", "ab", "a", false, []string{"user: ab"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSheet()
			if tc.user != "" {
				s.set("user", tc.user, "theirs")
			}
			text, held := setCell(t, s.guarded(t), "v0", tc.cell, "mine")
			if held != tc.held {
				t.Errorf("held is %v, want %v: %s", held, tc.held, text)
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("the model didn't read %q in %q", w, text)
				}
			}
			if tc.held && s.writes > 0 {
				t.Error("the edit ran")
			}
		})
	}
}

// A rebased edit hands the model a version that includes the user's change.
// If the result didn't list that change, the next edit would pass the check
// and overwrite it unseen.
func TestDocGuardListsEveryChangeBehindAVersion(t *testing.T) {
	s := newSheet()
	g := s.guarded(t)
	s.set("user", "b", "theirs")
	s.set("user", "c", "theirs")
	text, _ := setCell(t, g, "v0", "a", "mine")
	for _, want := range []string{"b = theirs", "c = theirs"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in the result of a rebased edit: %q", want, text)
		}
	}
	text, held := setCell(t, g, "v0", "b", "mine")
	if !held || !strings.Contains(text, "c = theirs") {
		t.Errorf("a held edit has to list the other changes too: %q", text)
	}
	if _, held := setCell(t, g, "v3", "b", "mine"); held {
		t.Error("an edit from a version whose changes the model read was held")
	}
}

// The user changes the same cell after the guard's check and before the
// tool's write.
func TestDocGuardChecksAgainWhenTheDocumentMovesMidCall(t *testing.T) {
	s := newSheet()
	s.beforeWrite = func() { s.set("user", "a", "theirs") }
	if text, held := setCell(t, s.guarded(t), "v0", "a", "mine"); !held {
		t.Errorf("the edit ran: %s", text)
	}
	s = newSheet()
	s.beforeWrite = func() { s.set("user", "b", "theirs") }
	if text, held := setCell(t, s.guarded(t), "v0", "a", "mine"); held || !strings.Contains(text, "b = theirs") {
		t.Errorf("held is %v: %s", held, text)
	}
	if s.cells["a"] != "mine" || s.cells["b"] != "theirs" {
		t.Errorf("got %v", s.cells)
	}
}

func TestDocGuardHoldsAnEditWithNoUsableVersion(t *testing.T) {
	g := newSheet().guarded(t)
	for base, want := range map[string]string{"": "base_version is missing", "v9": "no version \"v9\""} {
		if text, held := setCell(t, g, base, "a", "mine"); !held || !strings.Contains(text, want) {
			t.Errorf("from %q: held is %v, %q", base, held, text)
		}
	}
}

func TestDocGuardGivesUpOnADocumentThatKeepsMoving(t *testing.T) {
	s := newSheet()
	s.moving = true
	if text, held := setCell(t, s.guarded(t), "v0", "a", "mine"); !held || !strings.Contains(text, "kept changing") {
		t.Errorf("held is %v, %q", held, text)
	}
}

func TestDocGuardPassesOtherCallsThrough(t *testing.T) {
	res, err := newSheet().guarded(t).Call(context.Background(), "peek", nil)
	if err != nil || len(res.Content) != 1 || res.Content[0].Text != "peeked" {
		t.Errorf("got %v, %v", res, err)
	}
}

// The agent's own parallel edits share a base version. Neither is a change
// it hasn't seen, so all of them run, however many there are.
func TestDocGuardLetsOneReplysEditsRunTogether(t *testing.T) {
	s := newSheet()
	s.slow = time.Millisecond
	g := s.guarded(t)
	var wg sync.WaitGroup
	const edits = 30
	for i := range edits {
		cell := fmt.Sprintf("cell%d", i)
		wg.Go(func() {
			if text, held := setCell(t, g, "v0", cell, "mine"); held {
				t.Errorf("%s was held: %s", cell, text)
			}
		})
	}
	wg.Wait()
	if s.writes != edits {
		t.Errorf("%d edits ran, want %d", s.writes, edits)
	}
}

// The user changes the document while the approval prompt is open. A check in
// middleware would already have passed.
func TestDocGuardSeesAChangeMadeDuringTheApproval(t *testing.T) {
	s := newSheet()
	args, _ := json.Marshal(map[string]any{"base_version": "v0", "cell": "a", "text": "mine"})
	model := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "1", Name: "set", Args: core.NewRawJSON(args)}}},
		StubTurn{Text: "ok"},
	)
	approve := func(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
		s.set("user", "a", "theirs")
		return next(ctx, info)
	}
	r, err := NewRunner(RunnerConfig{Provider: model, Tools: s.guarded(t), MaxSteps: 1, ToolMiddleware: []ToolMiddleware{approve}})
	if err != nil {
		t.Fatal(err)
	}
	// MaxSteps is 1, so the second call also shows that the held edit was
	// free.
	if _, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "set a"}}, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if s.cells["a"] != "theirs" {
		t.Errorf("a is %q", s.cells["a"])
	}
	reqs := model.Requests()
	last := reqs[len(reqs)-1].Messages
	if got := last[len(last)-1].Text; !strings.HasPrefix(got, "Not done.") {
		t.Errorf("the model read %q", got)
	}
}

func TestDocGuardIgnoresTheAgentsOwnChanges(t *testing.T) {
	g := newSheet().guarded(t)
	setCell(t, g, "v0", "a", "first")
	if text, held := setCell(t, g, "v0", "a", "second"); held || strings.Contains(text, "first") {
		t.Errorf("held is %v: %q", held, text)
	}
}

// A change from before the latest request may be what the request is about,
// so the model may send its edit again. A newer one wins over the request.
func TestDocGuardSaysWhetherTheChangeIsNewerThanTheRequest(t *testing.T) {
	for after, want := range map[bool]string{false: "send it again", true: "don't send this edit again"} {
		s := newSheet()
		s.set("user", "a", "theirs")
		s.changes[0].AfterRequest = after
		if text, held := setCell(t, s.guarded(t), "v0", "a", "mine"); !held || !strings.Contains(text, want) {
			t.Errorf("AfterRequest %v: no %q in %q", after, want, text)
		}
	}
}
