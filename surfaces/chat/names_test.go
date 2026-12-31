package main

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/server/hostclient"
)

func (d *served) phone(t *testing.T) *hostclient.Session {
	t.Helper()
	return hostclient.New(d.url, hostclient.Options{By: "phone"}).Session("")
}

// The phone changes the session. This terminal says so, and its status line
// follows without a reload.
func TestAChangeOnAnotherClientShowsHere(t *testing.T) {
	ctx := context.Background()
	bothModes(t, func(t *testing.T, mode string) {
		d := serve(t, "ask")
		f := open(t, mode, d.client.Session(""))
		f.shows(t, "approvals ask")
		if _, err := d.phone(t).Dispatch(ctx, "/approve allow"); err != nil {
			t.Fatal(err)
		}
		from := f.at
		f.waitFor(t, from, "approval mode: allow (from phone)")
		f.waitFor(t, from, "approvals allow")
	})
	t.Run("plain", func(t *testing.T) {
		d := serve(t, "ask")
		p := d.terminal(t)
		p.shows(t, "> ")
		if _, err := d.phone(t).Dispatch(ctx, "/approve allow"); err != nil {
			t.Fatal(err)
		}
		p.shows(t, "approval mode: allow (from phone)")
		io.WriteString(p.keys, "/approve ask\n/quit\n")
		p.ends(t)
		if text := p.buf.String(); strings.Contains(text, "from terminal") || strings.Contains(text, "approval mode: ask") || strings.Count(text, "approval: ask") != 1 {
			t.Errorf("its own change doesn't show once:\n%s", text)
		}
	})
}

func TestAMessageFromAnotherClientSaysWhere(t *testing.T) {
	bothModes(t, func(t *testing.T, mode string) {
		d := serve(t, "allow", chakratest.StubTurn{Text: "first"}, chakratest.StubTurn{Text: "second"})
		f := open(t, mode, d.client.Session(""))
		f.shows(t, "message, or /command")
		if _, err := d.phone(t).Submit(context.Background(), "ship it", hostclient.SubmitOptions{}); err != nil {
			t.Fatal(err)
		}
		f.shows(t, "ship it  (from phone)")
		f.shows(t, "first")
		io.WriteString(f.keys, "mine\r")
		f.shows(t, "second")
		if text := f.buf.String(); strings.Contains(text, "from terminal") {
			t.Errorf("its own message says where it came from:\n%s", text)
		}
	})
}

// After a restart the prompt is gone, and the answer still shows.
func TestAnAnswerFromTheStoreShows(t *testing.T) {
	ev := host.HostEvent{Kind: host.HostElicitResolved, AskID: -1, By: "phone", Action: "accept", Approval: true, Message: "run make?\nwith a diff"}
	p := &askPanel{}
	p.show(confirmAsk(7, "Run it?"))
	if got := p.gone(askMessage(ev).(askGoneMsg)); got != "  approved on phone: run make?" || !p.asking() {
		t.Errorf("line %q, and the open ask is still up: %v", got, p.asking())
	}
}

func TestVerdicts(t *testing.T) {
	for _, tc := range []struct {
		action   string
		approval bool
		by, want string
	}{
		{"accept", true, "phone", "approved on phone"},
		{"accept", false, "phone", "answered on phone"},
		{"decline", true, "browser", "declined on browser"},
		{"cancel", true, "", "cancelled"},
		{"", true, "local", "answered on local"},
	} {
		if got := verdict(tc.action, tc.approval, tc.by); got != tc.want {
			t.Errorf("%q, %q", got, tc.want)
		}
	}
}

func TestTheStatusLineShowsApprovalsBeforeALongSessionID(t *testing.T) {
	if got, want := formatStatus("m", "s1", "allow", usageMsg{}, 0), "model m · approvals allow · session s1"; got != want {
		t.Errorf("formatStatus = %q, want %q", got, want)
	}
}

func TestAnAnswerShowsTheCommand(t *testing.T) {
	for question, want := range map[string]string{
		"run make?\nwith a diff": "run make?",
		"Run in the sandbox-exec sandbox:\n  git commit -m x\nin /repo": "Run in the sandbox-exec sandbox: git commit -m x",
		"Pick one:": "Pick one:",
	} {
		if got := questionTitle(question); got != want {
			t.Errorf("questionTitle(%q) = %q, want %q", question, got, want)
		}
	}
}
