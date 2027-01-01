package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/practice"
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
func newApp(p agent.Provider, tools agent.ToolSource, more ...host.AppOption) (*host.App, error) {
	return host.NewApp(&host.Config{
		Instructions: instructions + catalogText(),
		MaxSteps:     15,
		Approval:     &host.ApprovalConfig{Mode: "allow"},
	}, io.Discard, strings.NewReader(""), append([]host.AppOption{host.WithProvider(p), host.WithToolSource("screen", tools)}, more...)...)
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
	// edited says the user edited by hand, and heard says the change was in
	// what the model read at its next call.
	edited, heard bool
	// looks is what each look at the screen found, "" when it was fine.
	looks      []string
	unverified []string
	// breaks says the request was set up to break the layout.
	breaks bool
	answer string
	err    error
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
	// news is a change the model hasn't had a call since.
	news string
	// calls counts model calls.
	calls int
}

// watched is the model, seen by the player.
type watched struct {
	agent.Provider
	p *player
}

func (w watched) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	w.p.mu.Lock()
	w.p.calls++
	if news := w.p.news; news != "" {
		w.p.news = ""
		w.p.current.heard = slices.ContainsFunc(req.Messages, func(m agent.Message) bool { return strings.Contains(m.Text, news) })
	}
	w.p.mu.Unlock()
	return w.Provider.Stream(ctx, req)
}

// byHand makes the user's edit. The caller holds mu.
func (p *player) byHand(e edit) error {
	err := p.doc.apply(byUser, e)
	if err == nil {
		p.news, p.current.edited = e.String(), true
	}
	fmt.Fprintf(p.out, "      user   %s%s\n", e, because(err))
	return err
}

// On keeps the agent's answer.
func (p *player) On(ev host.HostEvent) {
	if ev.Kind == host.HostTurnDone && ev.Result != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.current.answer, p.current.unverified = ev.Result.Text, ev.Result.Unverified
	}
}

// looked records what a look at the screen found.
func (p *player) looked(res practice.Result, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case err != nil:
		fmt.Fprintf(p.out, "      look   nobody could: %v\n", err)
	case res.OK:
		p.current.looks = append(p.current.looks, "")
	default:
		found, _, _ := strings.Cut(res.Report, "\n")
		p.current.looks = append(p.current.looks, found)
		fmt.Fprintf(p.out, "      look   %s\n", found)
	}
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
	u := p.during
	if err != nil || u == nil || !u.matches(e) {
		u = nil
	} else {
		p.during = nil
	}
	act := func(late bool) {
		if u == nil || u.late != late {
			return
		}
		p.made = p.byHand(u.edit) == nil
		if !p.made {
			p.current.fate = fateNotMade
		}
	}
	act(false)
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
	act(true)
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
	for prop, v := range e.Props {
		if want, err := checkValue(n.Type, prop, v); err != nil || !reflect.DeepEqual(n.Props[prop], want) {
			return false
		}
	}
	return true
}

// result is a whole session.
type result struct {
	outcomes []outcome
	screen   *node
	// calls counts model calls.
	calls int
}

// play runs every request on model p, printing as it goes.
func play(ctx context.Context, p agent.Provider, look lookConfig, requests []request, out io.Writer) (result, error) {
	return playWith(ctx, p, look, requests, out, func(d *doc) (agent.ToolSource, []agent.StepStage, error) {
		g, err := docTools(d)
		if err != nil {
			return nil, nil, err
		}
		return g, []agent.StepStage{g.StepStage()}, nil
	})
}

func playWith(ctx context.Context, p agent.Provider, look lookConfig, requests []request, out io.Writer, toolsOver func(*doc) (agent.ToolSource, []agent.StepStage, error)) (result, error) {
	d := newDoc()
	tools, stages, err := toolsOver(d)
	if err != nil {
		return result{}, err
	}
	pl := &player{ToolSource: tools, doc: d, out: out}
	opts := []host.AppOption{host.WithStepStages(stages...), host.WithObserver(pl)}
	if look.judge != nil {
		ext, err := look.extension(d, pl.looked)
		if err != nil {
			return result{}, err
		}
		opts = append(opts, host.WithExtension(ext))
	}
	app, err := newApp(watched{p, pl}, pl, opts...)
	if err != nil {
		return result{}, err
	}
	defer app.Close()
	var outcomes []outcome
	for i, r := range requests {
		o := outcome{n: i + 1}
		fmt.Fprintf(out, "%3d  %s\n", o.n, r.say)
		pl.during, pl.made, pl.current = r.during, false, &o
		for _, e := range r.built {
			if err := d.apply(byUser, e); err != nil {
				return result{}, err
			}
		}
		if r.first != nil {
			if err := pl.byHand(*r.first); err != nil {
				o.err = err
			}
		}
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
		if o.edited && !o.heard {
			fmt.Fprintln(out, "      the agent didn't hear of it before its next step")
		}
		if !o.done {
			fmt.Fprintf(out, "      the request isn't done. The agent says: %s\n", o.answer)
		}
		for _, why := range o.unverified {
			fmt.Fprintf(out, "      unverified: %s\n", strings.ReplaceAll(why, "\n", " "))
		}
		if o.err != nil {
			fmt.Fprintf(out, "      error: %v\n", o.err)
		}
		o.breaks = r.breaks && look.judge != nil
		outcomes = append(outcomes, o)
	}
	return result{outcomes: outcomes, screen: d.snapshot(), calls: pl.calls}, nil
}

// summarize prints the totals.
func summarize(out io.Writer, model string, res result) {
	outcomes := res.outcomes
	var sent, valid, held, done, changes, edited, heard, looks, broken, unverified int
	fates := map[string]int{}
	for _, o := range outcomes {
		sent += o.sent
		valid += o.valid
		held += o.held
		looks += len(o.looks)
		for _, l := range o.looks {
			if l != "" {
				broken++
			}
		}
		unverified += len(o.unverified)
		if o.edited {
			edited++
		}
		if o.heard {
			heard++
		}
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
	fmt.Fprintf(out, "\nthe agent heard of the user's edit before its next step: %d of %d\nlooks at the screen: %d, and %d found a broken layout\nanswers nobody could verify: %d\nmodel calls: %d\n", heard, edited, looks, broken, unverified, res.calls)
}

// surprises lists where a scripted run differs from what's expected.
func surprises(outcomes []outcome, losses map[int]string) []string {
	var out []string
	for _, o := range outcomes {
		ticket, expected := losses[o.n]
		if o.edited && !o.heard {
			out = append(out, fmt.Sprintf("request %d: the agent didn't hear of the user's edit before its next step", o.n))
		}
		if caught := slices.ContainsFunc(o.looks, func(l string) bool { return l != "" }); caught != o.breaks {
			out = append(out, fmt.Sprintf("request %d: a look found a broken layout: %v, want %v", o.n, caught, o.breaks))
		}
		if len(o.unverified) > 0 {
			out = append(out, fmt.Sprintf("request %d: %s", o.n, o.unverified[0]))
		}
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
