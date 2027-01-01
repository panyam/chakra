package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

func compactionConfig(url string, maxTokens, keepRecent int) *Config {
	c := testConfig(url)
	c.Compaction = &CompactionConfig{MaxTokens: maxTokens, KeepRecent: keepRecent}
	return c
}

func TestAppCompactsWhenOverBudget(t *testing.T) {
	ts := startTestServer(t)
	// One StubProvider serves both roles (shared turn counter): the first
	// call is the summarizer Generate, the second is the chat Stream.
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{Text: "user prefers Go; earlier context compacted"},
		chakratest.StubTurn{Text: "final answer"},
	)
	var out strings.Builder
	// tiny budget so the very first turn's history trips compaction
	app, err := NewApp(compactionConfig(ts.URL, 5, 1), &out, strings.NewReader(""), WithProvider(stub))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// seed a long-ish history so the estimate exceeds the budget
	app.history = []agent.Message{
		{Role: agent.RoleUser, Text: strings.Repeat("long earlier context ", 5)},
		{Role: agent.RoleAssistant, Text: strings.Repeat("long earlier reply ", 5)},
	}

	if err := app.RunTurn(context.Background(), "what now?"); err != nil {
		t.Fatal(err)
	}

	// the chat model (second call) saw the compacted summary, not the raw head
	sawSummary := false
	for _, m := range stub.Requests()[1].Messages {
		if m.Role == agent.RoleSystem && strings.Contains(m.Text, "earlier context compacted") {
			sawSummary = true
		}
	}
	if !sawSummary {
		t.Fatal("chat model did not receive the compacted summary")
	}
}

func TestAppRejectsCompactionWithoutMaxTokens(t *testing.T) {
	ts := startTestServer(t)
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "x"})
	var out strings.Builder
	// MaxTokens unset (0) is invalid — NewApp must surface the error
	_, err := NewApp(compactionConfig(ts.URL, 0, 2), &out, strings.NewReader(""), WithProvider(stub))
	if err == nil {
		t.Fatal("expected NewApp to reject compaction without MaxTokens")
	}
}

// growSource has one tool, grow, which returns about 1000 tokens. It calls
// during with the number of the call first.
func growSource(t *testing.T, during func(call int)) *agent.FuncSource {
	t.Helper()
	var n atomic.Int64
	fs := agent.NewFuncSource()
	if err := agent.AddFunc(fs, "grow", "return a lot of text", func(context.Context, nowIn) (string, error) {
		during(int(n.Add(1)))
		return strings.Repeat("text", 1000), nil
	}); err != nil {
		t.Fatal(err)
	}
	return fs
}

// growTurn runs one turn that calls grow six times, and returns the steps at
// which the conversation was compacted. limit is compaction.maxTokens, and 0
// leaves the compaction block out.
func growTurn(t *testing.T, limit int, during func(app *App, call int)) []int {
	t.Helper()
	var turns []chakratest.StubTurn
	for i := range 6 {
		turns = append(turns, chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: fmt.Sprint("c", i), Name: "grow", Args: core.NewRawJSON(json.RawMessage(`{}`))}}})
	}
	chat := chakratest.NewStubProvider(append(turns, chakratest.StubTurn{Text: "done"})...)
	log := &runnerEventLog{}
	cfg := testConfig(startTestServer(t).URL)
	if limit != 0 {
		cfg.Compaction = &CompactionConfig{MaxTokens: limit, KeepRecent: 2}
	}
	var app *App
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProvider(summarizing{chat}), WithObserver(log),
		WithToolSource("grow", growSource(t, func(call int) { during(app, call) })))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	var steps []int
	for _, ev := range log.events {
		if ev.RunnerEvent.Kind == agent.EventCompaction {
			steps = append(steps, ev.RunnerEvent.Step)
		}
	}
	return steps
}

// summarizing answers a summary request itself, so it takes none of the chat
// model's scripted turns.
type summarizing struct{ agent.Provider }

func (summarizing) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return &agent.ProviderResponse{Text: "summary"}, nil
}

func TestCompactionLimitChangesDuringATurn(t *testing.T) {
	set := func(at, tokens int) func(*App, int) {
		return func(app *App, call int) {
			if call == at {
				if err := app.SetCompactAt(tokens); err != nil {
					t.Error(err)
				}
			}
		}
	}
	// Step n+1 follows call n, and has about n thousand tokens.
	for _, tc := range []struct {
		name   string
		limit  int
		during func(*App, int)
		want   []int
	}{
		{"unchanged", 3500, func(*App, int) {}, []int{5}},
		{"raised before it fires", 3500, set(4, 50000), nil},
		{"turned off", 3500, set(1, -1), nil},
		{"lowered", 50000, set(3, 2500), []int{4, 6}},
		{"turned on with no compaction block", 0, set(5, 3500), []int{6, 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := growTurn(t, tc.limit, tc.during); !slices.Equal(got, tc.want) {
				t.Errorf("compacted at steps %v, want %v", got, tc.want)
			}
		})
	}
}

// Lowering the limit while the summary is being written must not end the turn.
func TestLoweringTheLimitDuringASummaryKeepsTheTurn(t *testing.T) {
	limit := 40
	c := &liveCompactor{keepRecent: 1, limit: func() int { return limit }}
	c.provider = duringSummary{func() { limit = 1 }}
	long := agent.Message{Role: agent.RoleUser, Text: strings.Repeat("text", 40)}
	short := agent.Message{Role: agent.RoleUser, Text: strings.Repeat("text", 10)}
	got, err := c.Compact(context.Background(), []agent.Message{long, short})
	if err != nil {
		t.Fatal(err)
	}
	if limit != 1 || !c.Fits(got) {
		t.Errorf("limit %d, Fits = %v, want the summary judged by the limit it was written for", limit, c.Fits(got))
	}
}

type duringSummary struct{ do func() }

func (duringSummary) Stream(context.Context, agent.ProviderRequest) (agent.Stream, error) {
	return nil, errors.New("not used")
}

func (d duringSummary) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	d.do()
	return &agent.ProviderResponse{Text: "s"}, nil
}

// limitsApp has the connections wide, with its own limit, and local, with the
// config's. It saves picks beside the config file it returns.
func limitsApp(t *testing.T, opts ...AppOption) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{"compaction": {"maxTokens": 60000}, "connections": {"active": "wide", "connections": {
		"wide": {"type": "lmstudio", "model": "w", "compactAt": 150000}, "local": {"type": "lmstudio", "model": "l"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigWithOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	build := func(ConnectionConfig) (agent.Provider, error) { return chakratest.NewStubProvider(), nil }
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), append(opts, WithProviderBuilder(build), WithConfigOverlay(path))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app, path
}

func TestCompactAtFollowsTheConnection(t *testing.T) {
	app, _ := limitsApp(t)
	for _, tc := range []struct{ line, want string }{
		{"/compact-at", "compaction: at 150k tokens for wide"},
		{"/compact-at 200K", "compaction: at 200k tokens for wide"},
		{"/provider local", ""},
		{"/compact-at", "compaction: at 60k tokens for local"},
		{"/compact-at 20000", "compaction: at 20k tokens for local"},
		{"/compact-at off", "compaction: off for local"},
		{"/provider wide", ""},
		{"/compact-at", "compaction: at 200k tokens for wide"},
	} {
		res, err := app.Dispatch(context.Background(), tc.line)
		if err != nil || res.Message != tc.want {
			t.Errorf("%s: %q, %v, want %q", tc.line, res.Message, err, tc.want)
		}
	}
	for _, line := range []string{"/compact-at 0", "/compact-at -5", "/compact-at lots", "/compact-at 9999999m"} {
		if _, err := app.Dispatch(context.Background(), line); err == nil {
			t.Errorf("%s should be an error", line)
		}
	}
	if got := app.CompactAt(); got != 200000 {
		t.Errorf("a refused limit changed it to %d", got)
	}
}

func TestCompactAtIsSavedAndAnnounced(t *testing.T) {
	rec := &recordObserver{}
	app, path := limitsApp(t, WithObserver(rec))
	for _, line := range []string{"/compact-at", "/compact-at 150k", "/compact-at 90k"} {
		if _, err := app.Dispatch(context.Background(), line); err != nil {
			t.Fatal(err)
		}
	}
	if got := rec.updates(); len(got) != 1 || got[0].Message != "compaction: at 90k tokens for wide" {
		t.Errorf("announced %+v, want the one change", got)
	}
	cfg, err := LoadConfigWithOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.Connections.Connections["wide"]; c.CompactAt != 90000 || c.Model != "w" {
		t.Errorf("reloaded %+v, want the new limit and the same model", c)
	}
}

func TestCompactAtWarnsWhenTheKeptMessagesDoNotFit(t *testing.T) {
	app, _ := limitsApp(t)
	app.compactor.tail.Store(30000)
	res, err := app.Dispatch(context.Background(), "/compact-at 20k")
	if err != nil || !strings.Contains(res.Message, "the last 6 messages, and they are about 30k tokens") {
		t.Errorf("%q, %v, want a warning", res.Message, err)
	}
	if res, _ = app.Dispatch(context.Background(), "/compact-at 40k"); strings.Contains(res.Message, "\n") {
		t.Errorf("%q has a warning for a limit that fits", res.Message)
	}
}

func TestContextWindowCapsTheLimit(t *testing.T) {
	limits := func(t *testing.T, maxTokens int, conn ConnectionConfig) *compactLimits {
		t.Helper()
		cfg := &Config{Connections: &ConnectionsConfig{Connections: map[string]ConnectionConfig{"c": conn}}}
		if maxTokens != 0 {
			cfg.Compaction = &CompactionConfig{MaxTokens: maxTokens}
		}
		l, err := newCompactLimits(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, tc := range []struct {
		name      string
		maxTokens int
		conn      ConnectionConfig
		want      int
		capped    bool
	}{
		{"small window, the shared limit", 150000, ConnectionConfig{ContextWindow: 32000}, 18304, true},
		{"small window, its own limit", 60000, ConnectionConfig{ContextWindow: 32000, CompactAt: 150000}, 18304, true},
		{"a long reply takes its room", 150000, ConnectionConfig{ContextWindow: 128000, MaxTokens: 64000}, 25600, true},
		{"large window", 150000, ConnectionConfig{ContextWindow: 1000000}, 150000, false},
		{"already low enough", 10000, ConnectionConfig{ContextWindow: 32000}, 10000, false},
		{"unknown window", 150000, ConnectionConfig{}, 150000, false},
		{"off stays off", -1, ConnectionConfig{ContextWindow: 32000}, -1, false},
		{"no compaction block", 0, ConnectionConfig{ContextWindow: 32000}, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, capped := limits(t, tc.maxTokens, tc.conn).of("c"); got != tc.want || capped != tc.capped {
				t.Errorf("limit %d, capped %v, want %d, %v", got, capped, tc.want, tc.capped)
			}
		})
	}
	l := limits(t, 60000, ConnectionConfig{ContextWindow: 32000})
	l.set("c", 200000)
	if got, _ := l.of("c"); got != 18304 {
		t.Errorf("raised during a session to %d, want it capped", got)
	}
	for _, window := range []int{5000, -1} {
		cfg := &Config{Connections: &ConnectionsConfig{Connections: map[string]ConnectionConfig{"c": {ContextWindow: window}}}}
		if _, err := newCompactLimits(cfg); err == nil {
			t.Errorf("a window of %d has no room for a conversation, want an error", window)
		}
	}
}

func TestCompactAtSaysWhenTheWindowCapsIt(t *testing.T) {
	app, _ := limitsApp(t)
	app.compactLimits.caps["wide"] = 90000
	res, err := app.Dispatch(context.Background(), "/compact-at 200k")
	if want := "compaction: at 90k tokens for wide, the most its contextWindow allows"; err != nil || res.Message != want {
		t.Errorf("%q, %v, want %q", res.Message, err, want)
	}
}
