package host

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

// ticketExt opens tickets. The session was given T1.
type ticketExt struct {
	BaseExtension
	opened *[]string
}

func (ticketExt) Name() string { return "tickets" }

type ticketArgs struct {
	ID string `json:"id"`
}

func (e ticketExt) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "open_ticket", "opens a ticket", func(_ context.Context, in ticketArgs) (string, error) {
		*e.opened = append(*e.opened, in.ID)
		return "ticket " + in.ID, nil
	}, agent.ReadOnly())
	return src, err
}

func (ticketExt) Reach(_ context.Context, info agent.ToolCallInfo) []agent.Reach {
	if info.Call.Name != "open_ticket" {
		return nil
	}
	var in ticketArgs
	if json.Unmarshal(info.Call.Args.Raw(), &in) != nil {
		return nil
	}
	r := agent.Reach{Kind: "ticket", ID: in.ID, Action: "open", Where: agent.ReachOutside}
	if in.ID == "T1" {
		r.Where = agent.ReachInside
	}
	return []agent.Reach{r}
}

func openTicket(n int, id string) chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: fmt.Sprintf("c%d", n), Name: "open_ticket",
		Args: core.NewRawJSON(json.RawMessage(fmt.Sprintf(`{"id":%q}`, id)))}}}
}

// ticketSession is one session with a policy, and what happened in it.
type ticketSession struct {
	app    *App
	stub   *chakratest.StubProvider
	opened []string
	asked  []string
	answer map[string]any
}

func newTicketSession(t *testing.T, approval *ApprovalConfig, turns []chakratest.StubTurn, opts ...AppOption) *ticketSession {
	t.Helper()
	s := &ticketSession{stub: chakratest.NewStubProvider(turns...), answer: map[string]any{"confirm": true}}
	cfg := &Config{Model: ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Instructions: "test", Approval: approval}
	ui := func(_ context.Context, req core.ElicitationRequest) (core.ElicitationResult, error) {
		s.asked = append(s.asked, req.Message)
		return core.ElicitationResult{Action: "accept", Content: s.answer}, nil
	}
	app, err := NewApp(cfg, nil, strings.NewReader(""), append([]AppOption{
		WithProvider(s.stub), WithElicitationUI(ui), WithExtension(ticketExt{opened: &s.opened})}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	s.app = app
	return s
}

func (s *ticketSession) say(t *testing.T, text string) {
	t.Helper()
	if err := s.app.RunTurn(context.Background(), text); err != nil {
		t.Fatal(err)
	}
}

// toldLast is the last tool result the model read.
func (s *ticketSession) toldLast() string {
	for i := len(s.app.history) - 1; i >= 0; i-- {
		if s.app.history[i].Role == agent.RoleTool {
			return s.app.history[i].Text
		}
	}
	return ""
}

func TestApprovalOutside(t *testing.T) {
	for _, tc := range []struct {
		outside, id string
		yes         bool
		asks, opens bool
	}{
		{"allow", "T2", true, false, true},
		{"ask", "T2", true, true, true},
		{"ask", "T2", false, true, false},
		{"refuse", "T2", true, false, false},
		{"refuse", "T1", true, false, true},
		{"ask", "T1", true, false, true},
		{"", "T2", true, false, true},
	} {
		t.Run(fmt.Sprintf("%s %s yes=%v", tc.outside, tc.id, tc.yes), func(t *testing.T) {
			s := newTicketSession(t, &ApprovalConfig{Mode: "allow", Outside: tc.outside},
				[]chakratest.StubTurn{openTicket(1, tc.id), {Text: "done"}})
			s.answer["confirm"] = tc.yes
			s.say(t, "open it")
			if got := len(s.opened) == 1; got != tc.opens {
				t.Errorf("opened %v, want %v", got, tc.opens)
			}
			if got := len(s.asked) == 1; got != tc.asks {
				t.Errorf("asked %q, want a question: %v", s.asked, tc.asks)
			}
			if tc.asks && !strings.Contains(s.asked[0], "open ticket T2, outside this session") {
				t.Errorf("the question doesn't say what the call reaches: %q", s.asked[0])
			}
			if !tc.opens && !strings.Contains(s.toldLast(), "ticket T2, outside this session") {
				t.Errorf("the model was told %q", s.toldLast())
			}
		})
	}
}

// The user ticks the box, and the same ticket opens again unasked. Another
// ticket asks, and so does the same one in another run.
func TestAPolicyApprovalLastsForTheSession(t *testing.T) {
	s := newTicketSession(t, &ApprovalConfig{Mode: "allow", Outside: "ask"}, []chakratest.StubTurn{
		openTicket(1, "T2"), openTicket(2, "T2"), openTicket(3, "T3"), {Text: "done"},
		openTicket(4, "T2"), {Text: "done"},
	}, WithRunStore(store.NewInMemoryRunStore()))
	s.answer["session"] = true
	s.say(t, "open them")
	if len(s.opened) != 3 || len(s.asked) != 2 {
		t.Fatalf("opened %v after %d questions, want 3 after 2", s.opened, len(s.asked))
	}
	if err := s.app.AttachRun(context.Background(), "another"); err != nil {
		t.Fatal(err)
	}
	s.say(t, "open T2")
	if len(s.asked) != 3 {
		t.Errorf("%d questions, want a third in the new run", len(s.asked))
	}
}

// The policy sees who the session acts for, with no Approval in the config.
func TestWithPolicySeesWhoIsAsking(t *testing.T) {
	for _, tc := range []struct {
		user  string
		opens bool
	}{{"lead", true}, {"guest", false}} {
		t.Run(tc.user, func(t *testing.T) {
			s := newTicketSession(t, nil, []chakratest.StubTurn{openTicket(1, "T2"), {Text: "done"}}, WithPolicy(PolicyConfig{
				Principal: func(context.Context) *core.Claims { return &core.Claims{Subject: tc.user} },
				Decider: agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
					ok := len(req.NotGiven()) == 0 || req.Principal.Subject == "lead"
					return agent.PolicyDecision{Allow: ok, Reason: "only a lead opens other tickets"}, nil
				}),
			}))
			s.say(t, "open it")
			if got := len(s.opened) == 1; got != tc.opens {
				t.Errorf("opened %v, want %v", got, tc.opens)
			}
			if len(s.asked) != 0 {
				t.Errorf("asked %q", s.asked)
			}
		})
	}
}

// A trigger's turn reaches the policy as an event's, without the user's yes.
func TestAProactiveTurnIsNotTheUsers(t *testing.T) {
	var got []agent.SessionFacts
	s := newTicketSession(t, nil, []chakratest.StubTurn{{Text: "ok"}, openTicket(1, "T1"), {Text: "done"}}, WithPolicy(PolicyConfig{
		Decider: agent.PolicyDeciderFunc(func(_ context.Context, req agent.PolicyRequest) (agent.PolicyDecision, error) {
			got = append(got, req.Session)
			return agent.PolicyDecision{Allow: true}, nil
		}),
	}))
	s.say(t, "yes")
	firing := &agent.TriggerFiring{Binding: agent.TriggerBinding{Label: "deploy", Instructions: "Open T1."}}
	if err := s.app.runTurns(context.Background(), "t1", triggeredTurn(firing)); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].StartedBy != agent.StarterEvent || got[0].UserText != "" {
		t.Errorf("the policy saw %+v, want an event's turn with no user text", got)
	}
}

func TestPolicyConfigErrors(t *testing.T) {
	allow, err := OutsideDecider(OutsideAllow)
	if err != nil {
		t.Fatal(err)
	}
	team := &HostTeamConfig{Members: []TeamMemberConfig{{SubAgentConfig: SubAgentConfig{Name: "a"}}}}
	for name, tc := range map[string]struct {
		cfg  Config
		opts *PolicyConfig
		want string
	}{
		"a typo":              {Config{Approval: &ApprovalConfig{Outside: "alow"}}, nil, `approval.outside is "alow"`},
		"a relative readable": {Config{Approval: &ApprovalConfig{Outside: "ask", Readable: []string{"mod"}}}, nil, `"mod"`},
		"all readable":        {Config{Approval: &ApprovalConfig{Outside: "ask", Readable: []string{"/"}}}, nil, `"/"`},
		"readable alone":      {Config{Approval: &ApprovalConfig{Readable: []string{"/m"}}}, nil, "needs approval.outside"},
		"both":                {Config{Approval: &ApprovalConfig{Outside: "ask"}}, &PolicyConfig{Decider: allow}, "not both"},
		"a team":              {Config{Team: team}, &PolicyConfig{Decider: allow}, "team"},
		"no decider":          {Config{}, &PolicyConfig{}, "Decider is required"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := []AppOption{WithProvider(chakratest.NewStubProvider())}
			if tc.opts != nil {
				opts = append(opts, WithPolicy(*tc.opts))
			}
			app, err := NewApp(&tc.cfg, nil, strings.NewReader(""), opts...)
			if err == nil {
				app.Close()
				t.Fatal("NewApp accepted it")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// The terminal asks about the call, then about the session. A no ends it.
func TestPolicyAskOnTheTerminal(t *testing.T) {
	for typed, want := range map[string]map[string]any{
		"y\nn\n": {"confirm": true, "session": false},
		"y\ny\n": {"confirm": true, "session": true},
		"n\n":    nil,
	} {
		var out strings.Builder
		ui := terminalElicitationUI(bufio.NewReader(strings.NewReader(typed)), &out)
		res, err := ui(context.Background(), core.ElicitationRequest{Message: "Open T2?", RequestedSchema: policyAskSchema})
		if err != nil {
			t.Fatal(err)
		}
		if want == nil {
			if res.Action != "decline" || strings.Contains(out.String(), "rest of this session") {
				t.Errorf("%q gave %+v after %q, want a decline and one question", typed, res, out.String())
			}
			continue
		}
		if fmt.Sprint(res.Content) != fmt.Sprint(want) {
			t.Errorf("%q gave %v, want %v", typed, res.Content, want)
		}
	}
}
