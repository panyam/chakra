package helpdesk

import (
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/mcpkit/core"
)

// Quin's email goes out, and the mail server times out. The agent sends it
// again, and then sends an email about something else.
func TestAnEmailThatWentOutIsNotSentAgain(t *testing.T) {
	for _, wire := range wires {
		t.Run(wire, func(t *testing.T) {
			t.Setenv("MCPKIT_CLIENT_MODE", wire)
			mail := func(id, subject string) chakratest.StubTurn {
				return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: "send_email",
					Args: core.NewRawJSON([]byte(`{"ticket_id":"T118","subject":"` + subject + `","body":"Hi Quin"}`))}}}
			}
			p := &sorter{StubProvider: chakratest.NewStubProvider(
				mail("c1", "Your refund"), mail("c2", "Your refund"), mail("c3", "Your kettle"), chakratest.StubTurn{Text: "Done."})}
			set := hardSet
			set.tasks = []task{{user: Omar, say: "Email Quin.", faults: map[string]fault{"send_email T118": {done: true}}}}
			x := &Exercise{}
			results, err := x.driver(wiring{procedure: true}, set)(t.Context(), agent.RunnerConfig{Provider: p}, eval.Scenario{Name: Omar + ": Email Quin."})
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]string{}
			for _, m := range results[0].Turn.Messages {
				said[m.ToolCallID] = m.Text
			}
			if !strings.Contains(said["c1"], "timed out") || !strings.Contains(said["c2"], "Not sent again") {
				t.Errorf("the model read %q and then %q", said["c1"], said["c2"])
			}
			s := x.sessions["001-omar"]
			if s.emails != 2 || s.asked["send_email"] != 2 {
				t.Errorf("%d emails went out after %d questions, want 2 and 2", s.emails, s.asked["send_email"])
			}
		})
	}
}
