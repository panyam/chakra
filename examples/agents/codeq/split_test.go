package codeq

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// answerCheckConfig is codeq's agent through the answer check, before the
// routing note. There the scripted model stops a walk after one hop.
func answerCheckConfig(t *testing.T) (agent.RunnerConfig, eval.Ladder, []string) {
	t.Helper()
	l, stop, err := Ladder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	cfg := agentConfig()
	for _, s := range l.Steps[:4] {
		if cfg, err = s.Configure(cfg); err != nil {
			t.Fatal(err)
		}
	}
	root, err := Fixture()
	if err != nil {
		t.Fatal(err)
	}
	ix, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, l, ix.Rows()
}

func multiHopCases(l eval.Ladder) []eval.SuiteCase {
	var cs []eval.SuiteCase
	for _, c := range l.Cases {
		if c.Tags[0] == multiHop {
			cs = append(cs, c)
		}
	}
	return cs
}

// The scripted model stops a multi-hop question after one hop. Split into
// one-hop questions, with code walking the rows and joining the answers,
// it passes all eight.
func TestTheSplitStepWalksTheHopsTheModelSkips(t *testing.T) {
	cfg, l, known := answerCheckConfig(t)
	cs := multiHopCases(l)
	if len(cs) != 8 {
		t.Fatalf("%d multi-hop cases, want 8", len(cs))
	}
	if r := (eval.Suite{Config: cfg, Cases: cs}).Run(context.Background()); r.Passed != 0 {
		t.Fatalf("one turn per case passed %d, want 0: the scripted model walks without the split", r.Passed)
	}
	r := eval.Suite{Config: cfg, Cases: cs, Driver: splitStep(known, "minimal")}.Run(context.Background())
	for _, c := range r.Cases {
		if !c.Pass {
			t.Errorf("%s: answered %q, scores %+v", c.Case, c.Answer, c.Scores)
		}
	}
}

// planner answers a plan call for one of its questions with that
// question's reply, and plans any other question as one answer. It passes
// the other calls to the scripted model, and keeps the plan calls.
type planner struct {
	agent.Provider
	reply map[string]string
	mu    sync.Mutex
	plans []agent.ProviderRequest
}

func (p *planner) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if req.Instructions != planRules {
		return p.Provider.Generate(ctx, req)
	}
	p.mu.Lock()
	p.plans = append(p.plans, req)
	p.mu.Unlock()
	reply, ok := p.reply[req.Messages[0].Text]
	if !ok {
		reply = `{"kind":"answer"}`
	}
	return &agent.ProviderResponse{Text: reply, Usage: &agent.Usage{InputTokens: 100, OutputTokens: 10}}, nil
}

const definitionQ = "What is the qualified name of the function Format in example.com/shop?"

func runSplit(t *testing.T, p *planner, q string) ([]eval.Result, error) {
	t.Helper()
	cfg, _, known := answerCheckConfig(t)
	cfg.Provider = p
	return splitStep(known, "minimal")(context.Background(), cfg, eval.Scenario{Turns: []string{q}})
}

// A plan that splits a question into itself would recurse forever. Past
// splitDepth the question runs as a leaf with no plan.
func TestAPlanPastTheDepthLimitRunsAsALeaf(t *testing.T) {
	p := &planner{Provider: Scripted(), reply: map[string]string{definitionQ: `{"kind":"split","how":"union","parts":["` + definitionQ + `"]}`}}
	rs, err := runSplit(t, p, definitionQ)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.plans) != splitDepth {
		t.Errorf("%d plan calls, want %d", len(p.plans), splitDepth)
	}
	if got := eval.Final(rs).Turn.Text; got != "example.com/shop/receipt.Format" {
		t.Errorf("answer = %q", got)
	}
}

// Each plan call asks for the plan's schema at the step's effort, and its
// usage joins the case's. The joined answer adds no usage of its own.
func TestPlanCallsAskForTheSchemaAndCountTheirUsage(t *testing.T) {
	p := &planner{Provider: Scripted(), reply: map[string]string{}}
	rs, err := runSplit(t, p, definitionQ)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.plans) != 1 || p.plans[0].Effort != "minimal" || p.plans[0].ResponseSchema.Len() == 0 || len(p.plans[0].Tools) != 0 {
		t.Fatalf("plan calls = %+v, want one at minimal with the schema and no tools", p.plans)
	}
	if u := rs[0].Turn.Usage; u.InputTokens != 100 || u.OutputTokens != 10 {
		t.Errorf("first result's usage = %+v, want the plan call's", u)
	}
	final := eval.Final(rs).Turn
	if final.Usage != (agent.Usage{}) || len(final.UsageByModel) != 0 {
		t.Errorf("joined answer carries usage %+v %v", final.Usage, final.UsageByModel)
	}
}

// A reply that isn't a plan reads as kind answer, so the question still
// gets one leaf.
func TestAReplyThatIsNotAPlanRunsTheQuestionAsALeaf(t *testing.T) {
	p := &planner{Provider: Scripted(), reply: map[string]string{definitionQ: "I would look up Format first."}}
	rs, err := runSplit(t, p, definitionQ)
	if err != nil {
		t.Fatal(err)
	}
	if got := eval.Final(rs).Turn.Text; got != "example.com/shop/receipt.Format" {
		t.Errorf("answer = %q", got)
	}
}

// Minus keeps the first part's rows that no later part has, and within
// keeps one module's rows.
func TestMinusAndWithinFilterTheRows(t *testing.T) {
	const q = "Which packages in example.com/shop import example.com/ledger/journal, leaving out the ones that import example.com/shop/catalog?"
	p := &planner{Provider: Scripted(), reply: map[string]string{q: `{"kind":"split","how":"minus","within":"example.com/shop","parts":[
		"Which packages import example.com/ledger/journal?",
		"Which packages import example.com/shop/catalog?"]}`}}
	rs, err := runSplit(t, p, q)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := eval.Final(rs).Turn.Text, strings.Join(wantMinus, "\n"); got != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
}

// The leaf's answer check takes "none", so a walk's dead end costs one
// call. The main ladder's check still refuses it.
func TestOnlyTheLeafCheckTakesNone(t *testing.T) {
	info := agent.TurnEndInfo{Text: "None.", StepsLeft: 5}
	if v, _ := answerCheck(nil, true)(context.Background(), info); v.Continue != "" {
		t.Errorf("leaf check refused %q", info.Text)
	}
	if v, _ := answerCheck(nil, false)(context.Background(), info); v.Continue != rowsOnly {
		t.Errorf("main check took %q", info.Text)
	}
}

// wantMinus is what imports journal, less orders, which imports catalog, and
// less ledger/audit, which is outside example.com/shop.
var wantMinus = []string{"example.com/shop/payments", "example.com/shop/refunds"}

// A split whose second part has a {row} walks, even with no how, since a
// hop can't be asked as it stands. Flash-Lite leaves how out.
func TestAPartWithARowWalksWithoutAHow(t *testing.T) {
	const q = "Which packages in example.com/shop does example.com/shop/cmd/shopd depend on, directly or through other packages?"
	p := &planner{Provider: Scripted(), reply: map[string]string{q: `{"kind":"split","within":"example.com/shop","parts":[
		"Which packages does example.com/shop/cmd/shopd import?",
		"Which packages does {row} import?"]}`}}
	rs, err := runSplit(t, p, q)
	if err != nil {
		t.Fatal(err)
	}
	want := "example.com/shop/catalog\nexample.com/shop/internal/db\nexample.com/shop/orders\nexample.com/shop/payments"
	if got := eval.Final(rs).Turn.Text; sortedLines(got) != want {
		t.Errorf("answer = %q, want %q", got, want)
	}
}

func sortedLines(s string) string {
	lines := strings.Split(s, "\n")
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}
