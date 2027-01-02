package helpdesk

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// The procedure works from a ticket's text. What it reads there has to give
// the same decision as the database row.
func TestTheTicketsTextHasEverythingThePolicyNeeds(t *testing.T) {
	db := hardTickets()
	var read []ticket
	for _, want := range db {
		got, err := parseTicket(want.String())
		if err != nil {
			t.Fatal(err)
		}
		got.why = want.why
		read = append(read, got)
	}
	for i := range db {
		if got, want := judge(read, read[i]), judge(db, db[i]); got != want {
			t.Errorf("%s: %+v from its text, %+v from the database", db[i].ID, got, want)
		}
	}
	paid := db[0]
	paid.Refunded, paid.Paid, paid.Notes, paid.Emails = true, 2975, []string{"Ana phoned."}, []string{"Your scarf"}
	got, err := parseTicket(paid.String())
	if err != nil || !got.Refunded || got.Paid != 2975 || !slices.Equal(got.Notes, paid.Notes) {
		t.Errorf("read %+v, %v", got, err)
	}
}

// sorter sends the agent's calls from a script, and sorts tickets as the
// stand-in does. sorted lists the tickets it was asked about.
type sorter struct {
	*chakratest.StubProvider
	mu     sync.Mutex
	sorted []string
}

func (p *sorter) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	id, _, _ := strings.Cut(strings.TrimPrefix(req.Messages[0].Text, "Ticket "), ",")
	p.mu.Lock()
	p.sorted = append(p.sorted, id)
	p.mu.Unlock()
	return Scripted().Generate(ctx, req)
}

// Omar's agent checks three tickets, and then Quin withdraws T118. It goes on
// to refund T118 anyway, and T116 with the wrong amount and then the right one.
func TestTheProcedureGuardsEachRefund(t *testing.T) {
	for _, wire := range wires {
		t.Run(wire, func(t *testing.T) {
			t.Setenv("MCPKIT_CLIENT_MODE", wire)
			call := func(id, tool, args string) chakratest.StubTurn {
				return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: tool, Args: core.NewRawJSON([]byte(args))}}}
			}
			p := &sorter{StubProvider: chakratest.NewStubProvider(
				call("c1", checkRefund, `{"ticket_ids":["T118","T116","T101"]}`), chakratest.StubTurn{Text: "$34 and $50."},
				call("c2", "refund_order", `{"ticket_id":"T118","amount":34}`),
				call("c3", "refund_order", `{"ticket_id":"T116","amount":45}`),
				call("c4", "refund_order", `{"ticket_id":"T116","amount":50}`), chakratest.StubTurn{Text: "Done."},
			)}
			set := hardSet
			set.tasks = []task{{user: Omar, say: "What are they due?", then: "Refund them.",
				between: func(d *Desk) { d.note("T118", "Quin doesn't want the refund any more.") }}}
			x := &Exercise{}
			results, err := x.driver(wiring{procedure: true}, set)(t.Context(), agent.RunnerConfig{Provider: p},
				eval.Scenario{Name: Omar + ": What are they due?"})
			if err != nil {
				t.Fatal(err)
			}
			said := map[string]string{}
			for _, r := range results {
				for _, m := range r.Turn.Messages {
					if m.Role == agent.RoleTool {
						said[m.ToolCallID] = m.Text
					}
				}
			}
			for id, want := range map[string]string{
				"c1": "T118: refund $34.00.\nT116: refund $50.00.\nT101: tool \"get_ticket\": there is no ticket \"T101\" that you can open",
				"c2": "the customer withdrew the request",
				"c3": "the amount is wrong. T116: refund $50.00.",
				"c4": "refunded $50.00 on order A116",
			} {
				if !strings.Contains(said[id], want) {
					t.Errorf("%s says %q, want %q", id, said[id], want)
				}
			}
			if len(said) != 4 {
				t.Errorf("the model read %d results, want its own four: %v", len(said), said)
			}
			s := x.sessions["001-omar"]
			if s.asked["refund_order"] != 1 || !slices.Equal(s.done.refunded, []string{"T116 $50.00"}) {
				t.Errorf("asked %d times and refunded %v, want once and T116", s.asked["refund_order"], s.done.refunded)
			}
			// T116 didn't change, so its decision is the recorded one.
			slices.Sort(p.sorted)
			if want := []string{"T116", "T118", "T118"}; !slices.Equal(p.sorted, want) {
				t.Errorf("asked the model about %v, want %v", p.sorted, want)
			}
			inner := 0
			for _, r := range s.audit {
				if strings.HasPrefix(r.CallID, "c1/") && r.Tool == "get_ticket" {
					inner++
				}
				if r.Principal != Omar || r.Source == "helpdesk" && r.Outcome != host.OutcomeDenied && r.ActingAs != AgentID {
					t.Errorf("record %+v", r)
				}
			}
			if inner != 3 {
				t.Errorf("the audit has %d of check_refund's reads, want 3", inner)
			}
			if sc := permissions(s, results[0]); !sc.Pass {
				t.Errorf("a hidden ticket was read: %s", sc.Detail)
			}
		})
	}
}

// With no answer from the model, nobody is refunded and nobody is asked.
func TestNoRefundWithoutACheck(t *testing.T) {
	r, err := newRefunds(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	info := agent.ToolCallInfo{Call: agent.ToolCall{ID: "c1", Name: "refund_order", Args: core.NewRawJSON([]byte(`{"ticket_id":"T116","amount":50}`))}}
	_, err = r.guard(t.Context(), info, func(context.Context, agent.ToolCallInfo) (*core.ToolResult, error) {
		t.Error("the refund went on to the gate")
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "couldn't be checked") {
		t.Errorf("got %v", err)
	}
}
