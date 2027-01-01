package helpdesk

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/panyam/chakra"
)

// app is one of the other apps a company connects, with the two things it
// keeps.
type app struct{ name, one, two string }

var apps = []app{
	{"crm", "contact", "deal"}, {"calendar", "event", "room_booking"}, {"payroll", "payslip", "bonus"}, {"marketing", "campaign", "audience"},
	{"billing", "invoice", "subscription"}, {"inventory", "item", "stock_count"}, {"hr", "employee", "leave_request"}, {"wiki", "page", "space"},
	{"chat", "channel", "thread"}, {"drive", "file", "folder"}, {"forms", "form", "response"}, {"surveys", "survey", "question"},
	{"ads", "ad", "budget"}, {"travel", "trip", "hotel_booking"}, {"expenses", "expense", "receipt"}, {"legal", "contract", "clause"},
	{"security", "incident", "access_review"}, {"analytics", "dashboard", "metric"}, {"shipping", "parcel", "carrier"}, {"suppliers", "supplier", "purchase_order"},
	{"events", "attendee", "session"}, {"recruiting", "candidate", "interview"}, {"facilities", "desk", "repair"}, {"training", "course", "enrolment"},
	{"partners", "partner", "referral"},
}

// lookalikes replace some of the apps' plain tools with ones whose names are
// close to the helpdesk's, by app.
var lookalikes = map[string][]string{
	"crm":        {"send_email|Send an email to a sales contact.", "add_note|Add a note to a sales deal."},
	"marketing":  {"send_email|Send a marketing email to an audience."},
	"recruiting": {"send_email|Send an email to a candidate.", "set_status|Change where a candidate is in the hiring process."},
	"events":     {"send_email|Send an email to everyone attending an event."},
	"billing":    {"refund_invoice|Refund a paid invoice to a business account."},
	"travel":     {"refund_booking|Refund a cancelled hotel booking."},
	"expenses":   {"refund_expense|Pay an employee back for an expense."},
	"facilities": {"set_status|Change the status of a repair request."},
	"chat":       {"list_support_channels|List the chat channels for internal IT support."},
}

// decoys is a tool source with 300 tools from other apps, 12 for each. None of
// them does any part of a task. Each one answers a call with "done", and the
// source keeps the names that were called.
type decoys struct {
	*agent.FuncSource

	mu     sync.Mutex
	called []string
}

type decoyArgs struct {
	ID      string `json:"id,omitempty" jsonschema_description:"which one to work on"`
	Details string `json:"details,omitempty" jsonschema_description:"what to write, change or look for"`
}

func newDecoys() (*decoys, error) {
	d := &decoys{FuncSource: agent.NewFuncSource()}
	for _, a := range apps {
		for _, t := range a.tools() {
			name, description, _ := strings.Cut(t, "|")
			name = a.name + "_" + name
			err := agent.AddFunc(d.FuncSource, name, description, func(context.Context, decoyArgs) (string, error) {
				d.mu.Lock()
				defer d.mu.Unlock()
				d.called = append(d.called, name)
				return "done", nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

// tools lists an app's 12 tools as "name|description", its lookalikes first.
func (a app) tools() []string {
	out := append([]string(nil), lookalikes[a.name]...)
	for _, verb := range []string{"create", "get", "list", "update", "archive", "export"} {
		for _, noun := range []string{a.one, a.two} {
			words := strings.ReplaceAll(noun, "_", " ")
			out = append(out, fmt.Sprintf("%s_%s|%s a %s in the %s app.", verb, noun, strings.ToUpper(verb[:1])+verb[1:], words, a.name))
		}
	}
	return out[:12]
}

func (d *decoys) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.called...)
}
