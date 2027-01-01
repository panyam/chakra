package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

const instructions = `You edit one screen of an app. The user edits it too, by hand, at any time.

Read the screen with read_tree before you change something you haven't read yet. Make only the changes the user asks for, and use the ids they give. Keep the changes the user made by hand.
Every edit takes base_version, the version you last saw. read_tree and every edit give you a new one. Calls in one reply can share a version.
Calls in one reply run at the same time. So add a container in one reply, and add what goes in it in the next.
When you are done, answer in one short sentence.

The catalog has these components:
`

// newApp is the agent over the screen's tools.
func newApp(p agent.Provider, tools agent.ToolSource) (*host.App, error) {
	return host.NewApp(&host.Config{
		Instructions: instructions + catalogText(),
		MaxSteps:     15,
		Approval:     &host.ApprovalConfig{Mode: "allow"},
	}, io.Discard, strings.NewReader(""), host.WithProvider(p), host.WithToolSource("screen", tools))
}

// What happened to the user's change by the end of the turn.
const (
	fateNone       = ""
	fateKept       = "kept"
	fateLost       = "LOST"
	fateNotReached = "not reached" // the agent never made the call it waits for
	fateNotMade    = "not made"    // the screen refused the user's edit
)

// outcome is what one request did.
type outcome struct {
	n     int
	sent  int // edit calls
	valid int // edit calls that applied
	held  int // edit calls the guard held back
	fate  string
	done  bool
	err   error
}

// player plays the session, and sees every tool call between the agent and
// the screen.
type player struct {
	agent.ToolSource
	doc *doc
	out io.Writer

	// mu guards the rest. A reply's calls run in parallel.
	mu      sync.Mutex
	during  *userEdit
	made    bool
	current *outcome
}

// Call makes the user's edit first when it's time for it, then passes the
// agent's call on and prints how it went.
func (p *player) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	e, err := toEdit(name, args)
	if name == readTree {
		return p.ToolSource.Call(ctx, name, args)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if u := p.during; err == nil && u != nil && u.matches(e) {
		p.during = nil
		uerr := p.doc.apply(byUser, u.edit)
		p.made = uerr == nil
		if !p.made {
			p.current.fate = fateNotMade
		}
		fmt.Fprintf(p.out, "      user   %s%s\n", u.edit, because(uerr))
	}
	res, callErr := p.ToolSource.Call(ctx, name, args)
	p.current.sent++
	line := e.String()
	if err != nil {
		line = name
	}
	var held *agent.FreeResultError
	switch {
	case errors.As(callErr, &held):
		p.current.held++
		line += "  HELD BACK: " + strings.ReplaceAll(held.Text, "\n", "\n               ")
	case callErr != nil:
		line += because(callErr)
	case res.IsError:
		line += "  REFUSED: " + res.Content[0].Text
	default:
		p.current.valid++
		line += "  ok"
		if missing := missingFromPreview(p.doc.snapshot()); missing != "" {
			p.current.err = fmt.Errorf("the preview doesn't show %s", missing)
		}
	}
	fmt.Fprintf(p.out, "      agent  %s\n", line)
	return res, callErr
}

func because(err error) string {
	if err == nil {
		return ""
	}
	return "  FAILED: " + err.Error()
}

// missingFromPreview is the first component that the preview leaves out.
func missingFromPreview(root *node) string {
	out := renderScreen(root)
	var walk func(n *node) string
	walk = func(n *node) string {
		if !strings.Contains(out, fmt.Sprintf(`data-id="%s"`, n.ID)) {
			return n.ID
		}
		for _, k := range n.Children {
			if id := walk(k); id != "" {
				return id
			}
		}
		return ""
	}
	return walk(root)
}

// kept reports whether the user's change is still on the screen.
func kept(root *node, e edit) bool {
	n, parent := root.find(e.ID)
	if n == nil || e.Op == opRemove {
		return n == nil && e.Op == opRemove
	}
	switch e.Op {
	case opSet:
		want, err := checkValue(n.Type, e.Prop, e.Value)
		return err == nil && reflect.DeepEqual(n.Props[e.Prop], want)
	case opMove:
		// The agent may put something between the two, and the order still
		// holds.
		after := -1
		if parent != nil {
			after = parent.index(e.After)
		}
		return parent != nil && parent.ID == e.Parent && parent.index(e.ID) > after
	}
	return true
}

// play runs every request on model p, printing as it goes. It returns an
// outcome per request and the final screen.
func play(ctx context.Context, p agent.Provider, requests []request, out io.Writer) ([]outcome, *node, error) {
	return playWith(ctx, p, requests, out, docTools)
}

func playWith(ctx context.Context, p agent.Provider, requests []request, out io.Writer, toolsOver func(*doc) (agent.ToolSource, error)) ([]outcome, *node, error) {
	d := newDoc()
	tools, err := toolsOver(d)
	if err != nil {
		return nil, nil, err
	}
	pl := &player{ToolSource: tools, doc: d, out: out}
	app, err := newApp(p, pl)
	if err != nil {
		return nil, nil, err
	}
	defer app.Close()
	var outcomes []outcome
	for i, r := range requests {
		o := outcome{n: i + 1}
		fmt.Fprintf(out, "%3d  %s\n", o.n, r.say)
		pl.during, pl.made, pl.current = r.during, false, &o
		d.requested()
		if err := app.RunTurn(ctx, r.say); err != nil && o.err == nil {
			o.err = err
		}
		root := d.snapshot()
		switch {
		case pl.made && kept(root, r.during.edit):
			o.fate = fateKept
		case pl.made:
			o.fate = fateLost
		case r.during != nil && o.fate == fateNone:
			o.fate = fateNotReached
		}
		o.done = r.done(root)
		if r.during != nil {
			fmt.Fprintf(out, "      the user's change: %s\n", o.fate)
		}
		if !o.done {
			fmt.Fprintln(out, "      the request isn't done")
		}
		if o.err != nil {
			fmt.Fprintf(out, "      error: %v\n", o.err)
		}
		outcomes = append(outcomes, o)
	}
	return outcomes, d.snapshot(), nil
}

// summarize prints the totals.
func summarize(out io.Writer, model string, outcomes []outcome) {
	var sent, valid, held, done, changes int
	fates := map[string]int{}
	for _, o := range outcomes {
		sent += o.sent
		valid += o.valid
		held += o.held
		if o.done && o.err == nil {
			done++
		}
		if o.fate != fateNone {
			changes++
			fates[o.fate]++
		}
	}
	fmt.Fprintf(out, "\nmodel: %s\nrequests done: %d of %d\nedits that validated: %d of %d\nedits held back for a change the model hadn't seen: %d\n", model, done, len(outcomes), valid, sent-held, held)
	fmt.Fprintf(out, "the user's mid-plan changes: %d kept, %d lost, of %d", fates[fateKept], fates[fateLost], changes)
	if n := fates[fateNotReached] + fates[fateNotMade]; n > 0 {
		fmt.Fprintf(out, " (%d never happened)", n)
	}
	fmt.Fprintln(out)
}

// surprises lists where a scripted run differs from what's expected.
func surprises(outcomes []outcome, losses map[int]string) []string {
	var out []string
	for _, o := range outcomes {
		ticket, expected := losses[o.n]
		switch {
		case o.err != nil:
			out = append(out, fmt.Sprintf("request %d: %v", o.n, o.err))
		case !o.done:
			out = append(out, fmt.Sprintf("request %d isn't done", o.n))
		case o.fate == fateNotReached || o.fate == fateNotMade:
			out = append(out, fmt.Sprintf("request %d: the user's change was %s", o.n, o.fate))
		case o.fate == fateLost && !expected:
			out = append(out, fmt.Sprintf("request %d lost the user's change", o.n))
		case o.fate != fateLost && expected:
			out = append(out, fmt.Sprintf("request %d kept the user's change. Remove its line from expected.go (%s)", o.n, ticket))
		}
	}
	return out
}
