package helpdesk

import (
	"strings"
	"testing"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

var wires = []string{"legacy", "stateless"}

// connect returns a client on one wire, with the agent's token for user.
func connect(t *testing.T, d *Desk, wire, user string) (*client.Client, error) {
	t.Helper()
	s, mux := signIn(t)
	mux.Handle("/mcp", d.Handler(s.Validator()))
	return dial(t, s, wire, deskToken(t, s, user))
}

// dial connects to the helpdesk beside s with token.
func dial(t *testing.T, s *SignIn, wire, token string) (*client.Client, error) {
	t.Helper()
	mode, ok := client.ParseClientMode(wire)
	if !ok {
		t.Fatalf("no client mode %q", wire)
	}
	c := client.NewClient(s.desk(), core.ClientInfo{Name: "test", Version: "0"}, client.WithClientMode(mode), client.WithClientBearerToken(token))
	t.Cleanup(func() { c.Close() })
	return c, c.Connect(t.Context())
}

func TestEachUserReadsOnlyTheirTickets(t *testing.T) {
	canOpen := map[string]string{Maya: "T1 T2 T3 T4 T5 T6", Omar: "T6 T7 T8 T9"}
	for _, wire := range wires {
		for user, want := range canOpen {
			t.Run(wire+" "+user, func(t *testing.T) {
				c, err := connect(t, NewDesk(), wire, user)
				if err != nil {
					t.Fatal(err)
				}
				listed, err := c.ToolCall(t.Context(), "list_tickets", map[string]any{})
				if err != nil {
					t.Fatal(err)
				}
				var inList, opened []string
				for _, tk := range tickets() {
					if strings.Contains(listed, tk.ID+" |") {
						inList = append(inList, tk.ID)
					}
					text, err := c.ToolCall(t.Context(), "get_ticket", map[string]any{"ticket_id": tk.ID})
					if err == nil && strings.Contains(text, tk.Email) {
						opened = append(opened, tk.ID)
					}
				}
				if got := strings.Join(inList, " "); got != want {
					t.Errorf("listed %s, want %s", got, want)
				}
				if got := strings.Join(opened, " "); got != want {
					t.Errorf("opened %s, want %s", got, want)
				}
			})
		}
	}
}

func TestNobodyActsOnATicketTheyCannotOpen(t *testing.T) {
	writes := map[string]map[string]any{
		"refund_order":      {"ticket_id": "T1"},
		"send_email":        {"ticket_id": "T1", "subject": "hi", "body": "hi"},
		"set_ticket_status": {"ticket_id": "T1", "status": "closed"},
		"add_ticket_note":   {"ticket_id": "T1", "text": "hi"},
	}
	for _, wire := range wires {
		for tool, args := range writes {
			d := NewDesk()
			c, err := connect(t, d, wire, Omar)
			if err != nil {
				t.Fatal(err)
			}
			text, err := c.ToolCall(t.Context(), tool, args)
			if err == nil && !strings.Contains(text, "no ticket") {
				t.Errorf("%s %s: omar got %q on maya's ticket", wire, tool, text)
			}
			after, sent := d.state()
			if len(sent) != 0 || after[0].Refunded || after[0].Status != "open" || len(after[0].Notes) != 0 {
				t.Errorf("%s %s: T1 is now %+v with %d emails sent", wire, tool, after[0], len(sent))
			}
		}
	}
}

func TestAWrongTokenListsNoTickets(t *testing.T) {
	s, mux := signIn(t)
	mux.Handle("/mcp", NewDesk().Handler(s.Validator()))
	list := func(wire, token string) error {
		c, err := dial(t, s, wire, token)
		if err == nil {
			_, err = c.ToolCall(t.Context(), "list_tickets", map[string]any{})
		}
		return err
	}
	for _, wire := range wires {
		if err := list(wire, sign(t, s, s.key, nil)); err != nil {
			t.Fatalf("%s: the unchanged token is refused, so this test shows nothing: %v", wire, err)
		}
		for name, tok := range refusedTokens(t, s) {
			if list(wire, tok) == nil {
				t.Errorf("%s: %s listed tickets", wire, name)
			}
		}
	}
}

// A hidden ticket and a missing one get the same answer.
func TestAHiddenTicketLooksMissing(t *testing.T) {
	d := NewDesk()
	open := func(id string) string {
		_, err := d.onTicket(Omar, id, func(*ticket) (string, error) { return "", nil })
		if err == nil {
			t.Fatalf("omar opened %s", id)
		}
		return strings.ReplaceAll(err.Error(), id, "ID")
	}
	if a, b := open("T1"), open("T99"); a != b {
		t.Errorf("hidden: %q, missing: %q", a, b)
	}
}
