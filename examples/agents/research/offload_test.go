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

// offloadedParent is the lead agent's config at the sub-agents step.
func offloadedParent(t *testing.T) (agent.RunnerConfig, *rig) {
	t.Helper()
	r, err := newRig()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := withSubAgents(agent.RunnerConfig{Provider: Scripted()}, r.c, r.st, nil)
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
	// The second fetch gets the repeat stub, as a sub-agent sharing the
	// store would (#464). The citation check must still count the page.
	again := fetchText(t, cfg.Tools, p.url)
	if !strings.Contains(again, "identical to an earlier result") {
		t.Fatalf("second fetch of %s isn't the repeat stub:\n%s", p.url, again)
	}
	for _, s := range []string{stub, again} {
		msgs := []agent.Message{
			{Role: agent.RoleUser, Text: "q"},
			{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "1", Name: "fetch"}}},
			{Role: agent.RoleTool, ToolCallID: "1", Text: s},
		}
		v, err := citationCheck(r.c)(context.Background(), agent.TurnEndInfo{StepsLeft: 3, Text: "17\n" + p.url, Messages: msgs})
		if err != nil {
			t.Fatal(err)
		}
		if v.Continue != "" {
			t.Errorf("the citation check refused a page read through a stub: %s\n%s", v.Continue, s)
		}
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

// Each case's Setup clears the stores, so a page fetched in an earlier
// case isn't "identical to an earlier result" in the next.
func TestEachCaseStartsWithEmptyStores(t *testing.T) {
	cfg, r := offloadedParent(t)
	p := longPage(t, r.c)
	fetchText(t, cfg.Tools, p.url)
	if err := r.st.reset(); err != nil {
		t.Fatal(err)
	}
	if again := fetchText(t, cfg.Tools, p.url); strings.Contains(again, "identical to an earlier result") {
		t.Errorf("fetch in the next case gave the repeat stub, so the store kept the page:\n%s", again)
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

// Rows before the sub-agents show whole page chunks, and rows from the
// sub-agents on show stubs, on both question sets.
func TestRowsFromTheSubAgentsOnShowStubs(t *testing.T) {
	for _, build := range []func(context.Context) (eval.Ladder, func(), error){Ladder, HardLadder} {
		l, stop, err := build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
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
		offloaded := false
		for _, s := range r.Steps {
			if s.Err != "" {
				t.Fatalf("%s, %s: %s", l.Name, s.Step, s.Err)
			}
			offloaded = offloaded || s.Step == subAgentsStep
			if offloaded && rec.stubs[s.Step] == 0 {
				t.Errorf("%s, %s: no fetch result was a stub", l.Name, s.Step)
			}
			if !offloaded && (rec.stubs[s.Step] != 0 || rec.inline[s.Step] == 0) {
				t.Errorf("%s, %s: %d stubs and %d whole results, want only whole results", l.Name, s.Step, rec.stubs[s.Step], rec.inline[s.Step])
			}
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
