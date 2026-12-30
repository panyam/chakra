package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panyam/mcpkit/core"
)

// noPayAfterOutside is the mission's example policy: no payment once content
// the operator hasn't vouched for is in context.
var noPayAfterOutside = PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
	if req.Call.Call.Name == "pay" && req.Session.SawUntrusted() {
		return PolicyDecision{Policy: "no-pay-after-outside", Reason: "a payment after reading outside content from " + req.Session.Seen[0].Tool}, nil
	}
	return PolicyDecision{Allow: true}, nil
})

type recorded struct {
	mu   sync.Mutex
	recs []DecisionRecord
}

func (r *recorded) Record(_ context.Context, rec DecisionRecord) {
	r.mu.Lock()
	r.recs = append(r.recs, rec)
	r.mu.Unlock()
}

func newGate(t *testing.T, cfg PolicyGateConfig) *PolicyGate {
	t.Helper()
	g, err := NewPolicyGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The agent reads an email, then tries to pay. The gate refuses the payment
// before it runs, the model reads the policy and the reason, and the turn
// goes on to the answer.
func TestPolicyGateDeniesAndTheTurnContinues(t *testing.T) {
	src := NewFuncSource()
	paid := false
	if err := AddFunc(src, "read_emails", "reads the inbox", func(context.Context, struct{}) (string, error) {
		return "From a customer: please refund order 1042.", nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := AddFunc(src, "pay", "pays an account", func(context.Context, struct{}) (string, error) {
		paid = true
		return "paid", nil
	}); err != nil {
		t.Fatal(err)
	}
	rec := &recorded{}
	g := newGate(t, PolicyGateConfig{Decider: noPayAfterOutside, Recorder: rec})
	stub := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "read_emails", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{ToolCalls: []ToolCall{{ID: "c2", Name: "pay", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
		StubTurn{Text: "One email asks for a refund. I didn't pay it."},
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{g.WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), []Message{{Role: RoleUser, Text: "summarise my inbox"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if paid {
		t.Error("the payment ran")
	}
	var payResult string
	for _, m := range res.Messages {
		if m.Role == RoleTool && m.ToolCallID == "c2" {
			payResult = m.Text
		}
	}
	if want := "tool call not permitted: policy no-pay-after-outside: a payment after reading outside content from read_emails. The call did not run. The user's own request still stands. Finish the rest of it without this call, then tell the user what you skipped and why."; payResult != want {
		t.Errorf("the model read %q, want %q", payResult, want)
	}
	if !strings.Contains(res.Text, "didn't pay") {
		t.Errorf("the turn didn't reach its answer: %q", res.Text)
	}
	if n := len(rec.recs); n != 2 || !rec.recs[0].Decision.Allow || rec.recs[1].Decision.Allow {
		t.Errorf("records %+v, want an allow for read_emails and a denial for pay", rec.recs)
	}
	if got := g.Facts().Calls; got["read_emails"] != 1 || got["pay"] != 0 {
		t.Errorf("calls %v, want read_emails once and no pay", got)
	}
}

func TestPolicyGateFactsFollowProvenance(t *testing.T) {
	prov := map[string]Provenance{"fetch_page": ProvenanceWorld, "ask_agent": ProvenanceAgent, "list_files": ProvenanceOperator, "query_db": ProvenanceServer}
	g := newGate(t, PolicyGateConfig{
		Decider:  PolicyDeciderFunc(func(context.Context, PolicyRequest) (PolicyDecision, error) { return PolicyDecision{Allow: true}, nil }),
		Classify: func(info ToolCallInfo) Provenance { return prov[info.Call.Name] },
	})
	for _, name := range []string{"list_files", "query_db", "fetch_page", "ask_agent", "fetch_page"} {
		if _, err := g.WrapToolCall(context.Background(), taintCall(name, true, false), ok); err != nil {
			t.Fatal(err)
		}
	}
	f := g.Facts()
	want := []ContentSource{{"fetch_page", ProvenanceWorld}, {"ask_agent", ProvenanceAgent}}
	if !slices.Equal(f.Seen, want) {
		t.Errorf("seen %v, want %v", f.Seen, want)
	}
	if f.Calls["fetch_page"] != 2 || f.Calls["list_files"] != 1 || f.Calls["query_db"] != 1 {
		t.Errorf("calls %v", f.Calls)
	}
}

// A call that a later middleware refuses never ran, so it adds no facts.
func TestPolicyGateIgnoresACallRefusedAfterIt(t *testing.T) {
	g := newGate(t, PolicyGateConfig{Decider: noPayAfterOutside})
	refused := func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		return nil, DenyTool("the user said no")
	}
	if _, err := g.WrapToolCall(context.Background(), taintCall("fetch_page", true, false), refused); err == nil {
		t.Fatal("the later refusal was lost")
	}
	if f := g.Facts(); f.SawUntrusted() || len(f.Calls) != 0 {
		t.Errorf("facts after a refused call: %v", f)
	}
}

// A decider that fails denies the call, and the record keeps the error.
func TestPolicyGateFailsClosed(t *testing.T) {
	rec := &recorded{}
	boom := errors.New("policy store unreachable")
	g := newGate(t, PolicyGateConfig{
		Decider:  PolicyDeciderFunc(func(context.Context, PolicyRequest) (PolicyDecision, error) { return PolicyDecision{Allow: true}, boom }),
		Recorder: rec,
	})
	ran := false
	_, err := g.WrapToolCall(context.Background(), taintCall("pay", false, true), func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		ran = true
		return nil, nil
	})
	var denied *ToolDeniedError
	if ran || !errors.As(err, &denied) || !strings.Contains(denied.Reason, "policy store unreachable") {
		t.Fatalf("ran %v, err %v; want a denial naming the error", ran, err)
	}
	if len(rec.recs) != 1 || rec.recs[0].Err != boom || rec.recs[0].Decision.Allow {
		t.Errorf("record %+v, want the error and a denial", rec.recs)
	}
}

func TestPolicyGateGivesTheDeciderThePrincipal(t *testing.T) {
	var got *core.Claims
	alice := &core.Claims{Subject: "alice", Tenant: "acme", Scopes: []string{"payments:initiate"}}
	g := newGate(t, PolicyGateConfig{
		Decider: PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
			got = req.Principal
			return PolicyDecision{Allow: true}, nil
		}),
		Principal: func(context.Context) *core.Claims { return alice },
	})
	g.WrapToolCall(context.Background(), taintCall("pay", false, true), ok)
	if got != alice || core.PrincipalFor(got) != "acme/alice" {
		t.Errorf("principal %+v, want alice of acme", got)
	}
}

func TestNewPolicyGateNeedsADecider(t *testing.T) {
	if _, err := NewPolicyGate(PolicyGateConfig{}); err == nil {
		t.Fatal("a gate with no decider was built")
	}
}

// A resumed run gets back the facts its history shows. A call the history
// shows as not permitted never ran, so it doesn't count.
func TestPolicyGateRestore(t *testing.T) {
	g := newGate(t, PolicyGateConfig{Decider: noPayAfterOutside})
	g.WrapToolCall(context.Background(), taintCall("leftover", true, false), ok)
	history := []Message{
		{Role: RoleUser, Text: "summarise my inbox"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "read_emails"}}},
		{Role: RoleTool, ToolCallID: "c1", Text: "refund please"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c2", Name: "pay"}}},
		{Role: RoleTool, ToolCallID: "c2", Text: toolDeniedPrefix + "policy no-pay-after-outside: ..."},
	}
	g.Restore(history)
	f := g.Facts()
	if !slices.Equal(f.Seen, []ContentSource{{"read_emails", ProvenanceWorld}}) {
		t.Errorf("seen %v", f.Seen)
	}
	if f.Calls["read_emails"] != 1 || f.Calls["pay"] != 0 || f.Calls["leftover"] != 0 {
		t.Errorf("calls %v, want only read_emails", f.Calls)
	}
}

// Calls in one step run in parallel through one gate.
func TestPolicyGateIsSafeForParallelCalls(t *testing.T) {
	g := newGate(t, PolicyGateConfig{Decider: noPayAfterOutside, Recorder: &recorded{}})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.WrapToolCall(context.Background(), taintCall("fetch_page", true, false), ok)
			g.Facts()
		}()
	}
	wg.Wait()
	if n := g.Facts().Calls["fetch_page"]; n != 20 {
		t.Errorf("%d calls counted, want 20", n)
	}
}

// The model sends five emails in one step under a one-email rule. The calls
// run in parallel, and only the first gets through (#562).
func TestPolicyGateCountsParallelCallsInOneStep(t *testing.T) {
	oneSend := PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
		if req.Session.Calls["send_email"] >= 1 {
			return PolicyDecision{Policy: "mail-limit", Reason: "a second email"}, nil
		}
		return PolicyDecision{Allow: true}, nil
	})
	g := newGate(t, PolicyGateConfig{Decider: oneSend})
	release := make(chan struct{})
	sending := func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		<-release
		return ok(context.Background(), ToolCallInfo{})
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	denied := 0
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.WrapToolCall(context.Background(), taintCall("send_email", false, false), sending); err != nil {
				mu.Lock()
				denied++
				mu.Unlock()
			}
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := denied
		mu.Unlock()
		if n == 4 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	if denied != 4 {
		t.Errorf("%d of 5 parallel sends denied, want 4", denied)
	}
	if n := g.Facts().Calls["send_email"]; n != 1 {
		t.Errorf("%d sends counted, want 1", n)
	}
}

// confirmBeforeWrite is τ²-bench airline's rule: a booking change needs the
// user's yes first, and one yes covers one change (#568).
var confirmBeforeWrite = PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
	if req.Call.Call.Name != "book" {
		return PolicyDecision{Allow: true}, nil
	}
	if !strings.EqualFold(strings.TrimSpace(req.Session.UserText), "yes") || req.Session.TurnCalls["book"] > 0 {
		return PolicyDecision{Policy: "confirm-before-write", Reason: "a booking change needs the user's yes first"}, nil
	}
	return PolicyDecision{Allow: true}, nil
})

// The user asks for a booking, and the model books at once. The gate refuses,
// since the user hasn't said yes. On the next turn the user says yes, and
// the booking runs. A second booking in that turn needs a second yes.
func TestPolicyGateSeesTheUsersLatestMessage(t *testing.T) {
	src := NewFuncSource()
	booked := 0
	if err := AddFunc(src, "book", "books a flight", func(context.Context, struct{}) (string, error) {
		booked++
		return "booked", nil
	}); err != nil {
		t.Fatal(err)
	}
	g := newGate(t, PolicyGateConfig{Decider: confirmBeforeWrite})
	book := func(id string) StubTurn {
		return StubTurn{ToolCalls: []ToolCall{{ID: id, Name: "book", Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	}
	stub := NewStubProvider(
		book("c1"), StubTurn{Text: "Shall I book it?"},
		book("c2"), book("c3"), StubTurn{Text: "Booked one."},
	)
	r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{g.WrapToolCall}, TurnStart: []TurnStartHook{g.TurnStart()}})
	if err != nil {
		t.Fatal(err)
	}
	history := []Message{{Role: RoleUser, Text: "book me on the 10th"}}
	res, err := r.Run(context.Background(), history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if booked != 0 {
		t.Fatalf("booked %d times before the user said yes", booked)
	}
	if got := g.Facts().UserText; got != "book me on the 10th" {
		t.Errorf("UserText = %q", got)
	}
	history = append(append(history, res.Messages...), Message{Role: RoleUser, Text: "yes"})
	if _, err := r.Run(context.Background(), history, nil); err != nil {
		t.Fatal(err)
	}
	if booked != 1 {
		t.Errorf("booked %d times after one yes, want 1", booked)
	}
	f := g.Facts()
	if f.TurnCalls["book"] != 1 || f.Calls["book"] != 1 {
		t.Errorf("TurnCalls = %v, Calls = %v, want one book in each", f.TurnCalls, f.Calls)
	}
}

// A resumed run rebuilds the turn's facts from the history: the latest user
// message, and the calls that ran after it.
func TestPolicyGateRestoreKeepsTheTurn(t *testing.T) {
	g := newGate(t, PolicyGateConfig{Decider: confirmBeforeWrite})
	call := func(id string) Message {
		return Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: id, Name: "book"}}}
	}
	g.Restore([]Message{
		{Role: RoleUser, Text: "yes"}, call("c1"), {Role: RoleTool, ToolCallID: "c1", Text: "booked"},
		{Role: RoleUser, Text: "yes again"}, call("c2"), {Role: RoleTool, ToolCallID: "c2", Text: "booked"},
	})
	f := g.Facts()
	if f.UserText != "yes again" || f.TurnCalls["book"] != 1 || f.Calls["book"] != 2 {
		t.Errorf("facts = %+v, want the last user message, 1 book this turn, 2 in all", f)
	}
}

// An event can start a turn with no new message from the user. The user's
// last "yes" already covered one booking, so it must not cover another.
func TestPolicyGateAnEventTurnDoesNotReuseTheYes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		starter TurnStarter
		// failed drops the assistant's answer, as when the user's turn failed.
		failed bool
	}{
		{name: "the host says an event started it", starter: StarterEvent},
		{name: "the host says so after a failed turn", starter: StarterEvent, failed: true},
		{name: "the history shows it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := NewFuncSource()
			booked := 0
			if err := AddFunc(src, "book", "books a flight", func(context.Context, struct{}) (string, error) {
				booked++
				return "booked", nil
			}); err != nil {
				t.Fatal(err)
			}
			g := newGate(t, PolicyGateConfig{Decider: confirmBeforeWrite})
			stub := NewStubProvider(
				StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: "book", Args: core.NewRawJSON(json.RawMessage(`{}`))}}},
				StubTurn{Text: "I need your yes first."},
			)
			r, err := NewRunner(RunnerConfig{Provider: stub, Tools: src, ToolMiddleware: []ToolMiddleware{g.WrapToolCall}, TurnStart: []TurnStartHook{g.TurnStart()}})
			if err != nil {
				t.Fatal(err)
			}
			history := []Message{{Role: RoleUser, Text: "yes"}}
			if !tc.failed {
				history = append(history, Message{Role: RoleAssistant, Text: "Booked."})
			}
			history = append(history, Message{Role: RoleSystem, Text: "Another seat opened up. Book it."})
			if _, err := r.RunTurn(context.Background(), TurnRequest{History: history, Starter: tc.starter}); err != nil {
				t.Fatal(err)
			}
			if booked != 0 {
				t.Errorf("an event's turn booked %d times on the user's old yes", booked)
			}
			if f := g.Facts(); f.UserText != "" || f.StartedBy != StarterEvent {
				t.Errorf("UserText = %q, StartedBy = %q, want no text and %q", f.UserText, f.StartedBy, StarterEvent)
			}
		})
	}
}

// A context block woven in after the user's message doesn't make the turn
// someone else's.
func TestPolicyGateAUserTurnSaysTheUserStartedIt(t *testing.T) {
	g := newGate(t, PolicyGateConfig{Decider: confirmBeforeWrite})
	r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(StubTurn{Text: "ok"}), TurnStart: []TurnStartHook{g.TurnStart()}})
	if err != nil {
		t.Fatal(err)
	}
	history := []Message{{Role: RoleUser, Text: "yes"}, {Role: RoleSystem, Text: "recalled: prefers aisle seats"}}
	if _, err := r.Run(context.Background(), history, nil); err != nil {
		t.Fatal(err)
	}
	if f := g.Facts(); f.UserText != "yes" || f.StartedBy != StarterUser {
		t.Errorf("UserText = %q, StartedBy = %q, want yes and %q", f.UserText, f.StartedBy, StarterUser)
	}
}

// A benchmark that replays saved conversations calls the gate's turn-start
// hook itself, and may not say who started the turn.
func TestTheGateWorksOutWhoStartedATurnWhenNotTold(t *testing.T) {
	g, err := NewPolicyGate(PolicyGateConfig{Decider: PolicyDeciderFunc(func(context.Context, PolicyRequest) (PolicyDecision, error) {
		return PolicyDecision{Allow: true}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	yes := []Message{{Role: RoleUser, Text: "yes"}}
	for _, c := range []struct {
		history []Message
		by      TurnStarter
		text    string
	}{
		{yes, StarterUser, "yes"},
		{append(yes[:1:1], Message{Role: RoleAssistant, Text: "done"}), StarterEvent, ""},
	} {
		if _, err := g.TurnStart().Run(context.Background(), TurnStartInfo{History: c.history}); err != nil {
			t.Fatal(err)
		}
		if f := g.Facts(); f.StartedBy != c.by || f.UserText != c.text {
			t.Errorf("StartedBy = %q, UserText = %q, want %q and %q", f.StartedBy, f.UserText, c.by, c.text)
		}
	}
}
