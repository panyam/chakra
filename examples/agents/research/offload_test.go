package research

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// longPage is a corpus page well over the offload threshold.
func longPage(t *testing.T, c *corpus) *page {
	t.Helper()
	for _, p := range c.pages {
		if p.source == wikipedia && len(p.text) > 8000 {
			return p
		}
	}
	t.Fatal("no Wikipedia page over 8000 characters")
	return nil
}

// offloadedParent is the lead agent's config in the offload row.
func offloadedParent(t *testing.T) (agent.RunnerConfig, *rig) {
	t.Helper()
	r, err := newRig()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := withSubAgents(agent.RunnerConfig{Provider: Scripted()}, r.c, r.st, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, r
}

func fetchText(t *testing.T, tools agent.ToolSource, u string) string {
	t.Helper()
	res, err := tools.Call(context.Background(), "fetch", map[string]any{"url": u})
	if err != nil || res.IsError {
		t.Fatalf("fetch %s: %v %+v", u, err, res)
	}
	return res.Content[0].Text
}

func TestWholePagesFetchTheWholePage(t *testing.T) {
	c, err := loadCorpus()
	if err != nil {
		t.Fatal(err)
	}
	p := longPage(t, c)
	tools, err := c.wholePages("")
	if err != nil {
		t.Fatal(err)
	}
	if got := fetchText(t, tools, p.url); !strings.Contains(got, p.text) || !strings.HasPrefix(got, p.title+"\n"+p.url+"\n") {
		t.Errorf("fetch %s gave %d characters, want the title, the URL, then all %d of the page", p.url, len(got), len(p.text))
	}
}

// The lead agent's fetch gives a stub for a long page. The stub keeps the
// URL, so the citation check counts the page as read, and the agent can
// grep the page for a line that sits past the preview.
func TestAnOffloadedPageStaysCitableAndReadable(t *testing.T) {
	cfg, r := offloadedParent(t)
	p := longPage(t, r.c)
	stub := fetchText(t, cfg.Tools, p.url)
	if !strings.HasPrefix(stub, "[tool result ") || len(stub) > 1000 {
		t.Fatalf("fetch %s: want a stub under 1000 characters, got %d:\n%.300s", p.url, len(stub), stub)
	}
	msgs := []agent.Message{
		{Role: agent.RoleUser, Text: "q"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "1", Name: "fetch"}}},
		{Role: agent.RoleTool, ToolCallID: "1", Text: stub},
	}
	v, err := citationCheck(r.c)(context.Background(), agent.TurnEndInfo{StepsLeft: 3, Text: "17\n" + p.url, Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
	if v.Continue != "" {
		t.Errorf("the citation check refused a page read through a stub: %s", v.Continue)
	}

	ref := stub[strings.Index(stub, "stored as ")+len("stored as ") : strings.Index(stub, "]")]
	last := strings.TrimSpace(p.text[strings.LastIndex(strings.TrimSpace(p.text), "\n")+1:])
	res, err := cfg.Tools.Call(context.Background(), agent.ReadToolResultName, map[string]any{"ref": ref, "pattern": regexp.QuoteMeta(last)})
	if err != nil || res.IsError {
		t.Fatalf("read_tool_result: %v %+v", err, res)
	}
	if !strings.Contains(res.Content[0].Text, last) {
		t.Errorf("grepping the stored page for its last line %q gave:\n%s", last, res.Content[0].Text)
	}
}

// A store that already holds a page gives a stub with no preview. Each
// case's Setup clears the stores, so a page fetched in an earlier case
// comes back with its URL in view.
func TestEachCaseStartsWithEmptyStores(t *testing.T) {
	cfg, r := offloadedParent(t)
	p := longPage(t, r.c)
	if first := fetchText(t, cfg.Tools, p.url); !strings.Contains(first, p.url) {
		t.Fatalf("first fetch: the stub leaves out the URL:\n%s", first)
	}
	if err := r.st.reset(); err != nil {
		t.Fatal(err)
	}
	if again := fetchText(t, cfg.Tools, p.url); !strings.Contains(again, p.url) {
		t.Errorf("fetch in the next case: the stub leaves out the URL, so the store kept the page:\n%s", again)
	}
}

// pageRecorder answers as the scripted model, and notes under each ladder
// step whether any fetch result it was shown was a stub or a whole page.
type pageRecorder struct {
	agent.Provider
	mu     sync.Mutex
	step   string
	stubs  map[string]int
	inline map[string]int
}

func (r *pageRecorder) ProviderCapabilities() agent.Capabilities {
	return agent.CapabilitiesOf(r.Provider)
}

func (r *pageRecorder) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	names := map[string]string{}
	r.mu.Lock()
	for _, m := range req.Messages {
		for _, tc := range m.ToolCalls {
			names[tc.ID] = tc.Name
		}
		if m.Role == agent.RoleTool && names[m.ToolCallID] == "fetch" {
			if strings.HasPrefix(m.Text, "[tool result ") {
				r.stubs[r.step]++
			} else {
				r.inline[r.step]++
			}
		}
	}
	r.mu.Unlock()
	return r.Provider.Stream(ctx, req)
}

// The first row shows the sub-agents fetched pages in chunks, and the
// second shows them stubs. The scripted model never reads a page's text,
// so both rows pass the same cases.
func TestOnlyTheOffloadRowShowsStubs(t *testing.T) {
	for _, build := range []func(context.Context) (eval.Ladder, func(), error){OffloadLadder, OffloadHardLadder} {
		l, stop, err := build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		if len(l.Steps) != 2 || l.Steps[0].Name != subAgentsStep || l.Steps[1].Name != offloadStep {
			t.Fatalf("%s: steps %v, want %s then %s", l.Name, l.Steps, subAgentsStep, offloadStep)
		}
		rec := &pageRecorder{Provider: Scripted(), stubs: map[string]int{}, inline: map[string]int{}}
		for i := range l.Steps {
			name, configure := l.Steps[i].Name, l.Steps[i].Configure
			l.Steps[i].Configure = func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				rec.mu.Lock()
				rec.step = name
				rec.mu.Unlock()
				return configure(cfg)
			}
		}
		r := l.Run(context.Background(), eval.Suite{Config: agent.RunnerConfig{Provider: rec, Instructions: Instructions, MaxSteps: Agent().MaxSteps}})
		for _, s := range r.Steps {
			if s.Err != "" {
				t.Fatalf("%s, %s: %s", l.Name, s.Step, s.Err)
			}
			if s.Report.Passed != r.Steps[0].Report.Passed {
				t.Errorf("%s: %s passed %d, and %s passed %d", l.Name, s.Step, s.Report.Passed, r.Steps[0].Step, r.Steps[0].Report.Passed)
			}
		}
		if rec.stubs[subAgentsStep] != 0 || rec.inline[subAgentsStep] == 0 {
			t.Errorf("%s, %s: %d stubs and %d whole results, want only whole results", l.Name, subAgentsStep, rec.stubs[subAgentsStep], rec.inline[subAgentsStep])
		}
		if rec.stubs[offloadStep] == 0 {
			t.Errorf("%s, %s: no fetch result was a stub", l.Name, offloadStep)
		}
	}
}

// Each case's Setup clears the shared state, so two cases at once would
// wipe each other's notes, meter and stores.
func TestResearchRefusesParallelCases(t *testing.T) {
	if err := Agent().CheckPar(4); err == nil {
		t.Error("CheckPar(4) passed: research's cases share one state")
	}
}

// The main ladder fetches through offloaded pages from its sub-agents step
// on (#464).
func TestTheMainLadderOffloadsFromItsSubAgentsStep(t *testing.T) {
	r, err := newRig()
	if err != nil {
		t.Fatal(err)
	}
	cfg := agent.RunnerConfig{Provider: Scripted()}
	for _, s := range r.steps() {
		if cfg, err = s.Configure(cfg); err != nil {
			t.Fatal(err)
		}
		if s.Name == subAgentsStep {
			break
		}
	}
	p := longPage(t, r.c)
	if stub := fetchText(t, cfg.Tools, p.url); !strings.HasPrefix(stub, "[tool result ") {
		t.Errorf("fetch %s in the sub-agents step gave %d characters, want a stub", p.url, len(stub))
	}
}
