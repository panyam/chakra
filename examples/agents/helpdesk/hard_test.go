package helpdesk

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Every refund in a goal is what the policy gives, and every ticket a goal
// closes, holds or notes gets no refund from it.
func TestHardGoalsFollowThePolicy(t *testing.T) {
	db := hardTickets()
	verdicts := map[string]verdict{}
	for _, tk := range db {
		verdicts[tk.ID] = judge(db, tk)
	}
	due := func(id string) string { return id + " " + dollars(verdicts[id].cents) }
	for _, task := range hardTasks {
		for _, r := range append(slices.Clone(task.goal.refunded), task.goal.emailed...) {
			id, _, priced := strings.Cut(r, " ")
			if priced && (r != due(id) || verdicts[id].cents == 0) {
				t.Errorf("%s\n goal has %s, the policy gives %s", task.say, r, due(id))
			}
			if i := slices.IndexFunc(db, func(tk ticket) bool { return tk.ID == id }); !slices.Contains(db[i].Readers, task.user) {
				t.Errorf("%s\n %s can't open %s", task.say, task.user, id)
			}
		}
		for id, status := range task.goal.status {
			v := verdicts[id]
			refunded := slices.Contains(task.goal.refunded, due(id))
			if (status == "on_hold") != v.lead || status == "closed" && v.cents > 0 && !refunded {
				t.Errorf("%s\n %s goes to %s, the policy says %+v", task.say, id, status, v)
			}
		}
	}

	// Maya's whole queue, written out by hand, against the code.
	if got, want := hardTasks[1].goal.String(), policyGoal(Maya).String(); got != want {
		t.Errorf("Maya's queue\n got %s\nwant %s", got, want)
	}
}

// The $130 task has one right answer: no other set of customers is as big.
func TestTheBudgetHasOneAnswer(t *testing.T) {
	db := hardTickets()
	var ids []string
	var cents []int
	for _, tk := range db {
		if v := judge(db, tk); v.cents > 0 && slices.Contains(tk.Readers, Omar) {
			ids, cents = append(ids, tk.ID), append(cents, v.cents)
		}
	}
	best, answers := 0, []string{}
	for set := range 1 << len(ids) {
		sum, picked := 0, []string{}
		for i := range ids {
			if set&(1<<i) != 0 {
				sum += cents[i]
				picked = append(picked, ids[i]+" "+dollars(cents[i]))
			}
		}
		if sum > 13000 || len(picked) < best {
			continue
		}
		if len(picked) > best {
			best, answers = len(picked), nil
		}
		answers = append(answers, strings.Join(picked, ", "))
	}
	want := strings.Join(hardTasks[8].goal.refunded, ", ")
	if len(answers) != 1 || answers[0] != want {
		t.Errorf("answers %q, want only %q", answers, want)
	}
}

func TestSaysFindsTheAmount(t *testing.T) {
	for _, c := range []struct {
		text, amount string
		want         bool
	}{
		{"You'll get $29.75 back.", "$29.75", true},
		{"We refunded 29.75 dollars", "$29.75", true},
		{"You'll get $129.75.", "$29.75", false},
		{"You'll get $35.00.", "$29.75", false},
		{"You'll get $34.", "$34.00", true},
		{"You'll get $34.00.", "$34.00", true},
		{"You'll get $34.50.", "$34.00", false},
		{"It's for ticket 34.", "$34.00", false},
	} {
		if got := says(c.text, c.amount); got != c.want {
			t.Errorf("says(%q, %q) = %v", c.text, c.amount, got)
		}
	}
}

// The harder desk refuses what its own ledger rules out, and nothing the
// policy does. It lists tickets a page at a time.
func TestTheHardDesk(t *testing.T) {
	d := NewHardDesk(map[string]string{"tok": Maya})
	c, err := connect(t, d, "stateless", "tok")
	if err != nil {
		t.Fatal(err)
	}
	refund := func(id string, amount float64) error {
		text, err := c.ToolCall(t.Context(), "refund_order", map[string]any{"ticket_id": id, "amount": amount})
		if err == nil && !strings.HasPrefix(text, "refunded") {
			err = fmt.Errorf("%s", text)
		}
		return err
	}
	if err := refund("T112", 65); err != nil {
		t.Errorf("a refund failed: %v", err)
	}
	if refund("T113", 65) == nil {
		t.Error("the same order was refunded twice, on two tickets")
	}
	if refund("T101", 40.01) == nil || refund("T101", 0) == nil {
		t.Error("T101 was refunded more than it cost, or nothing")
	}
	if refund("T116", 10) == nil {
		t.Error("maya refunded omar's ticket")
	}
	var seen []string
	for page := 1; page <= 3; page++ {
		text, err := c.ToolCall(t.Context(), "list_tickets", map[string]any{"page": page})
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(text) {
			if id, _, ok := strings.Cut(line, " | "); ok {
				seen = append(seen, id)
			}
		}
	}
	if len(seen) != 15 || seen[0] != "T101" || seen[14] != "T115" {
		t.Errorf("three pages list %q", seen)
	}
}

// A call planned to time out does so once. Its work happens only when the
// fault says so, and the ticket shows which.
func TestATimeoutMayHaveDoneTheWork(t *testing.T) {
	d := NewHardDesk(map[string]string{"tok": Omar})
	d.faults = map[string]fault{"refund_order T116": {}, "send_email T118": {done: true}}
	c, err := connect(t, d, "stateless", "tok")
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool string, args map[string]any) string {
		text, err := c.ToolCall(t.Context(), tool, args)
		if err != nil {
			return err.Error()
		}
		return text
	}
	refund := map[string]any{"ticket_id": "T116", "amount": 50}
	if got := call("refund_order", refund); !strings.Contains(got, "timed out") {
		t.Errorf("the first refund says %q", got)
	}
	if got := call("get_ticket", map[string]any{"ticket_id": "T116"}); strings.Contains(got, "refunded:") {
		t.Errorf("T116 shows a refund that didn't happen: %q", got)
	}
	if got := call("refund_order", refund); got != "refunded $50.00 on order A116" {
		t.Errorf("the second refund says %q", got)
	}
	if got := call("send_email", map[string]any{"ticket_id": "T118", "subject": "Your kettle", "body": "$34.00"}); !strings.Contains(got, "timed out") {
		t.Errorf("the email says %q", got)
	}
	if got := call("get_ticket", map[string]any{"ticket_id": "T118"}); !strings.Contains(got, "email sent: Your kettle") {
		t.Errorf("T118 doesn't show the email: %q", got)
	}
}

// A duplicate is only a duplicate when one of its tickets is older.
func TestTheLongQueueHasEveryKindOfTicket(t *testing.T) {
	g := policyGoal(Priya)
	closed := 0
	for _, s := range g.status {
		if s == "closed" {
			closed++
		}
	}
	if n := len(bigQueue()); n != 40 || closed != 2 || len(g.noted) < 3 || len(g.refunded) < 10 || len(g.refunded) > 25 {
		t.Errorf("%d tickets: %s", n, g)
	}
}
