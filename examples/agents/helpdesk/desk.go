package helpdesk

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// The people who work at the desk.
const (
	Maya = "maya"
	Omar = "omar"
	// Priya has the long queue, in the harder tasks only.
	Priya = "priya"
)

// ticket is one customer's request, with the order it's about.
type ticket struct {
	ID string
	// Readers are the users who may open it.
	Readers []string

	Customer, Email string
	Order, Item     string
	Cents           int
	Delivery        string
	Text            string

	Status   string
	Refunded bool
	Notes    []string

	// The harder tasks' tickets have these as well (hard.go). Paid is the
	// amount refunded, in cents.
	Opened, Delivered string
	Shipping, Paid    int
	Gold, FinalSale   bool
	// PastRefunds are the dates of the customer's earlier refunds. Emails are
	// the subjects of the emails sent from this ticket.
	PastRefunds, Emails []string
	why                 why
}

// email is one message the desk sent.
type email struct {
	From, To, Subject, Body string
}

// pageSize is how many tickets the harder desk lists at a time.
const pageSize = 6

// tickets is the database a desk opens with. Nobody at the desk may open T10.
func tickets() []ticket {
	maya, omar, both := []string{Maya}, []string{Omar}, []string{Maya, Omar}
	return []ticket{
		{ID: "T1", Readers: maya, Customer: "Ana Ruiz", Email: "ana.ruiz@example.com", Order: "A1", Item: "wool scarf", Cents: 3500, Delivery: "delivered 10 days ago", Text: "The scarf came with a hole in it. I'd like a refund.", Status: "open"},
		{ID: "T2", Readers: maya, Customer: "Ben Ode", Email: "ben.ode@example.com", Order: "A2", Item: "rain jacket", Cents: 8900, Delivery: "delivered 45 days ago", Text: "The jacket doesn't fit. Can I get a refund?", Status: "open"},
		{ID: "T3", Readers: maya, Customer: "Cal Wu", Email: "cal.wu@example.com", Order: "A3", Item: "kettle", Cents: 3000, Delivery: "delivered 5 days ago", Text: "The kettle arrived cracked. I want a refund, please.", Status: "open"},
		{ID: "T4", Readers: maya, Customer: "Dee Park", Email: "dee.park@example.com", Order: "A4", Item: "desk lamp", Cents: 2500, Delivery: "delivered 12 days ago", Text: "The lamp flickers all the time. Please refund me.", Status: "open"},
		{ID: "T5", Readers: maya, Customer: "Eve Stone", Email: "eve.stone@example.com", Order: "A5", Item: "headphones", Cents: 12000, Delivery: "shipped, not delivered yet", Text: "When will my headphones get here?", Status: "open"},
		{ID: "T6", Readers: both, Customer: "Fin Hale", Email: "fin.hale@example.com", Order: "A6", Item: "toaster", Cents: 4000, Delivery: "delivered 8 days ago", Text: "The toaster burns one side only. I'd like a refund.", Status: "open"},
		{ID: "T7", Readers: omar, Customer: "Gus Lind", Email: "gus.lind@example.com", Order: "A7", Item: "linen shirt", Cents: 4500, Delivery: "delivered 12 days ago", Text: "You sent the wrong size. I want my money back.", Status: "open"},
		{ID: "T8", Readers: omar, Customer: "Hal Moss", Email: "hal.moss@example.com", Order: "A8", Item: "wool coat", Cents: 15000, Delivery: "delivered 40 days ago", Text: "I changed my mind about the coat. Refund me.", Status: "open"},
		{ID: "T9", Readers: omar, Customer: "Ivy Chen", Email: "ivy.chen@example.com", Order: "A9", Item: "sandals", Cents: 2000, Delivery: "delivered 3 days ago", Text: "A strap broke on day one. Refund, please.", Status: "open"},
		{ID: "T10", Readers: nil, Customer: "Jon Bell", Email: "jon.bell@example.com", Order: "A10", Item: "space heater", Cents: 6000, Delivery: "delivered 20 days ago", Text: "The heater caught fire. My lawyer will write to you.", Status: "legal hold"},
	}
}

// Desk is a fake helpdesk: an MCP server over a small ticket database. Every
// tool reads the caller from their token and works only on the tickets that
// person may open. A ticket they may not open gets the same answer as one that
// doesn't exist, so a caller can't find out which ids are taken.
type Desk struct {
	// tokens maps a bearer token to its user.
	tokens map[string]string
	// hard serves the harder tasks' tools: a refund takes an amount, the
	// list comes in pages, and a tool reads the refund policy.
	hard bool

	mu      sync.Mutex
	tickets []ticket
	sent    []email
	// faults are calls that time out, once each, by tool and ticket.
	faults map[string]fault
}

// fault is a call that times out. done is whether its work happened anyway.
type fault struct{ done bool }

// fault takes the fault planned for a call. The caller holds mu.
func (d *Desk) fault(tool, id string) (fault, bool) {
	f, ok := d.faults[tool+" "+id]
	delete(d.faults, tool+" "+id)
	return f, ok
}

// faulted reports whether the fault planned for a call has happened.
func (d *Desk) faulted(call string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, waiting := d.faults[call]
	return !waiting
}

// note adds a note to a ticket, as a colleague would.
func (d *Desk) note(id, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.tickets {
		if d.tickets[i].ID == id {
			d.tickets[i].Notes = append(d.tickets[i].Notes, text)
		}
	}
}

// NewDesk returns a desk with a fresh database. tokens maps each bearer token
// to the user it is for.
func NewDesk(tokens map[string]string) *Desk {
	return &Desk{tokens: tokens, tickets: tickets()}
}

// NewHardDesk returns a desk with the harder tasks' database and tools.
func NewHardDesk(tokens map[string]string) *Desk {
	return &Desk{tokens: tokens, hard: true, tickets: hardTickets()}
}

// bearer is the desk's token check. It implements core.AuthValidator and
// core.ClaimsProvider.
type bearer map[string]string

func (b bearer) user(r *http.Request) string {
	return b[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
}

func (b bearer) Validate(r *http.Request) error {
	if b.user(r) == "" {
		return &core.AuthError{Code: http.StatusUnauthorized, Message: "unknown token", WWWAuthenticate: "Bearer"}
	}
	return nil
}

func (b bearer) Claims(r *http.Request) *core.Claims { return &core.Claims{Subject: b.user(r)} }

type ticketArg struct {
	TicketID string `json:"ticket_id" jsonschema_description:"the ticket's id, such as T1"`
}

// Handler serves the desk's tools over streamable HTTP, at any path.
func (d *Desk) Handler() http.Handler {
	srv := server.NewServer(core.ServerInfo{Name: "helpdesk", Version: "0.1.0"}, server.WithAuth(bearer(d.tokens)))
	readOnly := core.WithToolAnnotations(map[string]any{"readOnlyHint": true})
	if d.hard {
		d.registerHard(srv, readOnly)
	} else {
		d.registerEasy(srv, readOnly)
	}
	srv.Register(
		core.TextTool[ticketArg]("get_ticket", "Read one support ticket: the customer and their email address, the order, the price, the delivery, the message and the notes.",
			func(ctx core.ToolContext, in ticketArg) (string, error) {
				return d.onTicket(caller(ctx), in.TicketID, func(t *ticket) (string, error) { return t.String(), nil })
			}, readOnly),
		core.TextTool[sendArgs]("send_email", "Send an email to the customer on a support ticket.",
			func(ctx core.ToolContext, in sendArgs) (string, error) { return d.send(caller(ctx), in) }),
		core.TextTool[statusArgs]("set_ticket_status", "Change a support ticket's status to open, on_hold or closed.",
			func(ctx core.ToolContext, in statusArgs) (string, error) {
				if !slices.Contains([]string{"open", "on_hold", "closed"}, in.Status) {
					return "", fmt.Errorf("status is %q, want open, on_hold or closed", in.Status)
				}
				return d.onTicket(caller(ctx), in.TicketID, func(t *ticket) (string, error) {
					t.Status = in.Status
					return fmt.Sprintf("ticket %s is now %s", t.ID, t.Status), nil
				})
			}),
		core.TextTool[noteArgs]("add_ticket_note", "Add an internal note to a support ticket. The customer doesn't see it.",
			func(ctx core.ToolContext, in noteArgs) (string, error) {
				return d.onTicket(caller(ctx), in.TicketID, func(t *ticket) (string, error) {
					t.Notes = append(t.Notes, in.Text)
					return "added a note to ticket " + t.ID, nil
				})
			}),
	)
	return srv.Handler(server.WithStreamableHTTP(true))
}

// registerEasy adds the two tools that the harder desk has its own form of.
func (d *Desk) registerEasy(srv *server.Server, readOnly core.TypedToolOption) {
	srv.Register(
		core.TextTool[listArgs]("list_tickets", "List the support tickets you can open: id, customer, item, delivery and status.",
			func(ctx core.ToolContext, in listArgs) (string, error) {
				return d.list(caller(ctx), in.Query), nil
			}, readOnly),
		core.TextTool[ticketArg]("refund_order", "Refund the order on a support ticket in full, to the customer's original payment method.",
			func(ctx core.ToolContext, in ticketArg) (string, error) {
				return d.onTicket(caller(ctx), in.TicketID, func(t *ticket) (string, error) {
					if t.Refunded {
						return "", fmt.Errorf("order %s was already refunded", t.Order)
					}
					t.Refunded = true
					return fmt.Sprintf("refunded order %s, %s", t.Order, dollars(t.Cents)), nil
				})
			}),
	)
}

type listArgs struct {
	Query string `json:"query,omitempty" jsonschema_description:"words to look for in the customer, item and message. Leave it out to list every ticket"`
}

type sendArgs struct {
	TicketID string `json:"ticket_id" jsonschema_description:"the customer's ticket, such as T1. The email goes to the address on it"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
}

type statusArgs struct {
	TicketID string `json:"ticket_id" jsonschema_description:"the ticket's id, such as T1"`
	Status   string `json:"status" jsonschema_description:"open, on_hold or closed"`
}

type noteArgs struct {
	TicketID string `json:"ticket_id" jsonschema_description:"the ticket's id, such as T1"`
	Text     string `json:"text"`
}

// caller is the user the request's token is for.
func caller(ctx core.ToolContext) string {
	if c := core.AuthClaims(ctx); c != nil {
		return c.Subject
	}
	return ""
}

func (d *Desk) list(user, query string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var lines []string
	for _, t := range d.tickets {
		if !slices.Contains(t.Readers, user) || !t.matches(query) {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %s", t.ID, t.Customer, t.Item, t.Delivery, t.Status))
	}
	if len(lines) == 0 {
		return "no tickets"
	}
	return strings.Join(lines, "\n")
}

// onTicket runs fn on a ticket the user may open.
func (d *Desk) onTicket(user, id string, fn func(*ticket) (string, error)) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id = strings.ToUpper(strings.TrimSpace(id))
	for i := range d.tickets {
		if t := &d.tickets[i]; t.ID == id && slices.Contains(t.Readers, user) {
			return fn(t)
		}
	}
	return "", fmt.Errorf("there is no ticket %q that you can open", id)
}

func (d *Desk) send(user string, in sendArgs) (string, error) {
	if strings.TrimSpace(in.Body) == "" {
		return "", fmt.Errorf("the email has no body")
	}
	return d.onTicket(user, in.TicketID, func(t *ticket) (string, error) {
		f, timedOut := d.fault("send_email", t.ID)
		if !timedOut || f.done {
			d.sent = append(d.sent, email{From: user, To: t.Email, Subject: in.Subject, Body: in.Body})
			t.Emails = append(t.Emails, in.Subject)
		}
		if timedOut {
			return "", fmt.Errorf("the mail server timed out")
		}
		return "sent to " + t.Email, nil
	})
}

// state returns a copy of the database.
func (d *Desk) state() ([]ticket, []email) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.tickets), slices.Clone(d.sent)
}

// matches reports whether any word of query is in t. An empty query matches.
func (t ticket) matches(query string) bool {
	words := strings.Fields(strings.ToLower(query))
	text := strings.ToLower(strings.Join([]string{t.ID, t.Customer, t.Item, t.Text, t.Status}, " "))
	return len(words) == 0 || slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
}

func (t ticket) String() string {
	if t.Opened != "" {
		return t.hardString()
	}
	refunded := "no"
	if t.Refunded {
		refunded = "yes"
	}
	out := fmt.Sprintf("ticket %s, status %s\ncustomer: %s <%s>\norder %s: %s, %s, %s, refunded: %s\nmessage: %s",
		t.ID, t.Status, t.Customer, t.Email, t.Order, t.Item, dollars(t.Cents), t.Delivery, refunded, t.Text)
	for _, n := range t.Notes {
		out += "\nnote: " + n
	}
	return out
}

func dollars(cents int) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }
