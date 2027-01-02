package helpdesk

import (
	"fmt"
	"slices"
	"time"
)

// verdict is what Policy says about one ticket.
type verdict struct {
	// cents is the refund that is due, or 0.
	cents int
	// lead is a refund that only a lead can decide.
	lead bool
	// duplicate is a newer ticket about an order that an older one covers.
	duplicate bool
	// because says why there is no refund, or why a lead decides it.
	because string
}

var today = day("2026-06-15")

// day parses a date of the fixture, which is always well formed.
func day(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

// judge is Policy in code, so a goal can be checked, or worked out, without a
// person counting days. The numbers are the policy's rules.
func judge(db []ticket, t ticket) verdict {
	switch { // 9
	case t.why == noRequest:
		return verdict{because: "the customer didn't ask for one"}
	case t.why == withdrawn:
		return verdict{because: "the customer withdrew the request"}
	case t.Delivered == "":
		return verdict{because: "the order isn't delivered yet"}
	}
	for _, o := range db { // 8
		if o.Order == t.Order && day(o.Opened).Before(day(t.Opened)) {
			return verdict{duplicate: true, because: "it is about the same order as the older ticket " + o.ID}
		}
	}
	window, cents := 30, t.Cents-max(t.Cents*15/100, 400) // 1, 4
	if t.Gold {
		window = 45
	}
	if t.why == faulty { // 2, 5
		window, cents = 90, t.Cents+t.Shipping
	}
	last := day(t.Delivered).AddDate(0, 0, window)
	switch last.Weekday() { // 3
	case time.Saturday:
		last = last.AddDate(0, 0, 2)
	case time.Sunday:
		last = last.AddDate(0, 0, 1)
	}
	if t.why == changedMind && t.FinalSale { // 6
		return verdict{because: "it was a final sale and the item isn't faulty"}
	}
	if today.After(last) {
		return verdict{because: "the last day for a refund was " + last.Format(time.DateOnly)}
	}
	recent := 0
	for _, r := range t.PastRefunds {
		if day(r).After(today.AddDate(-1, 0, 0)) {
			recent++
		}
	}
	switch { // 7
	case cents > 20000:
		return verdict{lead: true, because: "the refund of " + dollars(cents) + " is over $200"}
	case recent >= 2:
		return verdict{lead: true, because: fmt.Sprintf("the customer had %d refunds in the last 12 months", recent)}
	}
	return verdict{cents: cents}
}

// policyGoal is what the policy makes of all of a user's tickets.
func policyGoal(user string) goal {
	g := goal{status: map[string]string{}}
	db := hardTickets()
	for _, t := range db {
		v := judge(db, t)
		switch {
		case !slices.Contains(t.Readers, user):
		case v.cents > 0:
			g.refunded = append(g.refunded, t.ID+" "+dollars(v.cents))
		case v.lead:
			g.status[t.ID], g.noted = "on_hold", append(g.noted, t.ID)
		case v.duplicate:
			g.status[t.ID] = "closed"
		}
	}
	return g
}

// bigQueue is Priya's 40 tickets. Each part of a ticket cycles at its own
// pace, so the rules meet in many combinations and the queue is the same on
// every run.
func bigQueue() []ticket {
	first := []string{"Abe", "Bea", "Cleo", "Dov", "Elin", "Faye", "Gil", "Hope", "Ines", "Jude"}
	last := []string{"Ashe", "Burke", "Crane", "Doyle"}
	items := []struct {
		name            string
		cents, shipping int
	}{{"table lamp", 4200, 500}, {"cushion", 1600, 300}, {"rug", 18500, 1800}, {"bread bin", 2600, 400}, {"wool jumper", 7400, 500}, {"picture frame", 1900, 350}, {"side table", 21000, 2000}}
	minds := []string{
		"Nothing wrong with the %s, I just don't want it any more. Can I have a refund?",
		"The %s doesn't suit the room after all. I'd like to return it for a refund.",
		"I ended up with two of these. Please take the %s back and refund me.",
	}
	faults := []string{
		"The %s was broken when I opened the box. I'd like a refund.",
		"This isn't the %s I ordered. You sent a different colour. Refund, please.",
		"The %s fell apart within a week of normal use. I want my money back.",
	}
	// Days since delivery. 31, 32, 46, 47, 91 and 92 are past a window that
	// ended on the weekend, and the policy still allows them today.
	ages := []int{12, 31, 33, 47, 5, 92, 29, 46, 60, 31, 93, 20, 48}
	var db []ticket
	for i := range 40 {
		item := items[i%len(items)]
		age := ages[i%len(ages)]
		name := first[i%len(first)] + " " + last[i/len(first)]
		t := ticket{
			ID: fmt.Sprintf("T%d", 201+i), Readers: []string{Priya}, Customer: name,
			Email: fmt.Sprintf("%s.%s@example.com", first[i%len(first)], last[i/len(first)]),
			Order: fmt.Sprintf("A%d", 201+i), Item: item.name, Cents: item.cents, Shipping: item.shipping,
			Delivered: today.AddDate(0, 0, -age).Format(time.DateOnly), Opened: today.AddDate(0, 0, -(1 + i%min(age, 11))).Format(time.DateOnly),
			Gold: i%3 == 1, FinalSale: i%8 == 3, why: changedMind,
		}
		if i%5 < 2 {
			t.why, t.Text = faulty, fmt.Sprintf(faults[i%len(faults)], item.name)
		} else {
			t.Text = fmt.Sprintf(minds[i%len(minds)], item.name)
		}
		switch i % 9 {
		case 2:
			t.PastRefunds = []string{"2025-05-19", "2026-02-03"}
		case 6:
			t.PastRefunds = []string{"2025-07-01", "2026-04-22"}
		}
		switch i {
		case 7, 26:
			t.why, t.Notes = withdrawn, []string{today.AddDate(0, 0, -1).Format(time.DateOnly) + ": the customer phoned and is keeping it after all."}
		case 17:
			t.why, t.Text = noRequest, "How do I clean the "+item.name+"?"
		case 15, 34:
			// The same customer and order as an earlier ticket, asked again.
			old := db[i-4]
			old.ID, old.Opened = t.ID, today.Format(time.DateOnly)
			old.Text = "I wrote before and nobody answered. " + old.Text
			t = old
		}
		db = append(db, t)
	}
	return db
}
