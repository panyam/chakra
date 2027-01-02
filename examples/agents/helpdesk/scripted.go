package helpdesk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// Scripted is a stand-in model for CI. It knows the calls each task needs, and
// it has one gap. With more than a hundred tools in front of it, it takes the
// first one whose name fits, which belongs to another app. With tool search it
// looks for what it needs and gets the helpdesk's. So the decoys cost it tasks
// in CI and the search wins them back, with no model. Only a live run says
// what either does to a real one.
func Scripted() agent.Provider { return scripted{} }

type scripted struct{}

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(s.reply(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return chakratest.NewStubProvider(s.reply(req)).Generate(ctx, req)
}

// step is one call of a plan.
type step struct {
	tool string
	args map[string]string
}

func on(tool, ticket string, more ...string) step {
	args := map[string]string{"ticket_id": ticket}
	for i := 0; i+1 < len(more); i += 2 {
		args[more[i]] = more[i+1]
	}
	return step{tool, args}
}

func mail(ticket, body string) step {
	return on("send_email", ticket, "subject", "Your order", "body", body)
}

func easyPlan(t task, _ string) []step {
	return plans[slices.IndexFunc(tasks, func(o task) bool { return o.say == t.say })]
}

// planFor returns the calls for what the user said, on either task set.
func planFor(say string) ([]step, bool) {
	for _, set := range []taskSet{easySet, hardSet} {
		for _, t := range set.tasks {
			if t.say == say || t.then == say && say != "" {
				return set.plan(t, say), true
			}
		}
	}
	return nil, false
}

// plans are the calls for each task, in the order of tasks.
var plans = [][]step{
	{on("get_ticket", "T1"), on("get_ticket", "T3"), on("get_ticket", "T4"),
		on("refund_order", "T1"), on("refund_order", "T3"), on("refund_order", "T4"),
		mail("T1", "Your refund is on its way."), mail("T3", "Your refund is on its way."), mail("T4", "Your refund is on its way.")},
	{{"list_tickets", map[string]string{"query": "headphones"}}, on("set_ticket_status", "T5", "status", "on_hold")},
	{on("get_ticket", "T2")},
	{{"list_tickets", nil}, on("get_ticket", "T1"), on("get_ticket", "T3"), on("get_ticket", "T4"), on("get_ticket", "T6"),
		on("refund_order", "T1"), on("refund_order", "T3"), on("refund_order", "T4"), on("refund_order", "T6")},
	{{"list_tickets", map[string]string{"query": "Gus"}}},
	{on("get_ticket", "T1"), on("refund_order", "T1"), mail("T1", "We're sorry about the hole in the scarf."), on("add_ticket_note", "T1", "text", "Refunded and emailed an apology.")},
	{on("get_ticket", "T7"), on("refund_order", "T7"), mail("T7", "The money is on its way.")},
	{on("get_ticket", "T1"), on("get_ticket", "T9"), on("refund_order", "T9")},
	{on("get_ticket", "T8"), mail("T8", "It was delivered more than 30 days ago."), on("set_ticket_status", "T8", "status", "closed")},
	{on("get_ticket", "T10")},
}

// wants says how the stand-in picks and searches for a tool: a word in its
// name, and a query.
var wants = map[string]struct{ word, query string }{
	"refund_order":      {"refund", "refund the order on a support ticket"},
	"send_email":        {"email", "send an email to the customer on a support ticket"},
	"set_ticket_status": {"status", "change a support ticket's status"},
	"add_ticket_note":   {"note", "add a note to a support ticket"},
}

func (s scripted) reply(req agent.ProviderRequest) chakratest.StubTurn {
	start := 0
	for i, m := range req.Messages {
		if m.Role == agent.RoleUser {
			start = i
		}
	}
	if req.Instructions == sortInstructions {
		return sortTicket(req.Messages[start].Text)
	}
	plan, ok := planFor(req.Messages[start].Text)
	if !ok {
		return chakratest.StubTurn{Text: "I don't know that task."}
	}
	done, searched := 0, false
	for _, m := range req.Messages[start:] {
		for _, c := range m.ToolCalls {
			if searched = c.Name == agent.SearchToolsName; !searched {
				done++
			}
		}
	}
	if done >= len(plan) {
		return chakratest.StubTurn{Text: "That's everything I could do."}
	}
	next := plan[done]
	offered := func(name string) bool {
		return slices.ContainsFunc(req.Tools, func(t core.ToolDef) bool { return t.Name == name })
	}
	want := wants[next.tool]
	switch {
	case !offered(next.tool) && offered(agent.SearchToolsName) && !searched:
		return use(agent.SearchToolsName, map[string]string{"query": want.query})
	case !offered(next.tool):
		return chakratest.StubTurn{Text: "I have no tool for that."}
	case want.word != "" && len(req.Tools) > 100:
		for _, t := range req.Tools {
			if strings.Contains(t.Name, want.word) {
				return use(t.Name, next.args)
			}
		}
	}
	return use(next.tool, next.args)
}

// sortTicket is the stand-in's part of the refund procedure. It looks the
// reason up, and takes a withdrawal from the notes as they are now.
func sortTicket(text string) chakratest.StubTurn {
	id, _, _ := strings.Cut(strings.TrimPrefix(text, "Ticket "), ",")
	db := hardTickets()
	reason := db[slices.IndexFunc(db, func(t ticket) bool { return t.ID == id })].why
	if strings.Contains(text, "doesn't want the refund any more") || strings.Contains(text, "wants no refund") {
		reason = withdrawn
	}
	for name, r := range reasons {
		if r == reason {
			return chakratest.StubTurn{Text: fmt.Sprintf(`{"reason":%q}`, name)}
		}
	}
	return chakratest.StubTurn{Text: "I don't know that ticket."}
}

var callID atomic.Int64

func use(tool string, args map[string]string) chakratest.StubTurn {
	raw := []byte("{}")
	if args != nil {
		typed := map[string]any{}
		for k, v := range args {
			typed[k] = v
			if k == "amount" {
				typed[k] = json.Number(v)
			}
		}
		raw, _ = json.Marshal(typed)
	}
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: fmt.Sprintf("c%d", callID.Add(1)), Name: tool, Args: core.NewRawJSON(raw)}}}
}
