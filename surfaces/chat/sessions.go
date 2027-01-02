package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/hostclient"
)

// switcher runs the commands that pick, name and delete a server's sessions,
// with --connect. They run here and not on the server, so picking a session
// moves this terminal and no other client. A nil switcher handles nothing, and
// /sessions then goes to the App.
type switcher struct {
	c       *hostclient.Client
	current string
	// here is the folder this terminal is in. The picker puts its sessions
	// first.
	here string
}

func newSwitcher(c *hostclient.Client, current string) *switcher {
	here, _ := os.Getwd()
	return &switcher{c: c, current: current, here: here}
}

// switched is the outcome of a session command. One field is set.
type switched struct {
	next    *hostclient.Session // go on with this session
	list    []*webv1.Session    // show these to pick from
	message string
}

const sessionsUsage = "usage: /sessions [new [preset] | <id> | find <text> | rename <id> <title> | delete <id>]"

// owns reports whether line is a session command.
func (w *switcher) owns(line string) bool {
	if w == nil {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	return name == "/sessions" || name == "/resume"
}

func (w *switcher) run(ctx context.Context, line string) (switched, error) {
	name, args, _ := strings.Cut(strings.TrimSpace(line), " ")
	args = strings.TrimSpace(args)
	verb, rest, _ := strings.Cut(args, " ")
	rest = strings.TrimSpace(rest)
	if name == "/resume" {
		if args == "" {
			return switched{}, errors.New("usage: /resume <id>")
		}
		return w.pick(ctx, args)
	}
	switch verb {
	case "", "more", "find":
		return w.find(ctx, rest)
	case "new":
		var o hostclient.CreateOptions
		if rest != "" {
			o.Preset = &webv1.Preset{Name: rest}
		}
		s, err := w.c.CreateSession(ctx, o)
		return switched{next: s}, err
	case "rename":
		id, title, _ := strings.Cut(rest, " ")
		if title = strings.TrimSpace(title); id == "" || title == "" {
			return switched{}, errors.New(sessionsUsage)
		}
		return switched{message: "renamed to " + printable(title)}, w.c.Session(id).SetTitle(ctx, title)
	case "delete":
		switch rest {
		case "":
			return switched{}, errors.New(sessionsUsage)
		case w.current:
			return switched{}, errors.New("this terminal is on that session. Switch to another one first")
		}
		return switched{message: "deleted " + printable(rest)}, w.c.Session(rest).Delete(ctx)
	}
	if rest != "" {
		return switched{}, errors.New(sessionsUsage)
	}
	return w.pick(ctx, verb)
}

func (w *switcher) pick(ctx context.Context, id string) (switched, error) {
	if id == w.current {
		return switched{message: "already on this session"}, nil
	}
	s := w.c.Session(id)
	if _, err := s.Status(ctx); err != nil {
		return switched{}, fmt.Errorf("no session %q: %w", id, err)
	}
	return switched{next: s}, nil
}

// find lists the sessions with text in the title or the id.
func (w *switcher) find(ctx context.Context, text string) (switched, error) {
	all, err := w.c.Sessions(ctx)
	if err != nil {
		return switched{}, err
	}
	list := []*webv1.Session{}
	for _, s := range all {
		if strings.Contains(strings.ToLower(s.GetTitle()+"\n"+s.GetSessionId()), strings.ToLower(text)) {
			list = append(list, s)
		}
	}
	return switched{list: list}, nil
}

// complete returns the ids that /resume or /sessions can take.
func (w *switcher) complete(ctx context.Context, prefix string) []string {
	all, err := w.c.Sessions(ctx)
	if err != nil {
		return nil
	}
	var ids []string
	for _, s := range all {
		if strings.HasPrefix(s.GetSessionId(), prefix) {
			ids = append(ids, s.GetSessionId())
		}
	}
	return ids
}

// sessionTitle is a session's name on the screen. Another user or a model may
// have written it.
func sessionTitle(s *webv1.Session) string {
	if t := strings.ReplaceAll(printable(s.GetTitle()), "\n", " "); t != "" {
		if r := []rune(t); len(r) > 40 {
			return string(r[:39]) + "…"
		}
		return t
	}
	return "(no title)"
}

// sessionDetail says what a session is doing and when it was last used.
func sessionDetail(s *webv1.Session, current string) string {
	var parts []string
	switch s.GetStatus() {
	case webv1.SessionStatus_SESSION_STATUS_RUNNING:
		parts = append(parts, "running")
	case webv1.SessionStatus_SESSION_STATUS_WAITING:
		parts = append(parts, "waiting for an answer")
	}
	if at := s.GetUpdatedAt(); at != nil {
		parts = append(parts, ago(time.Since(at.AsTime())))
	}
	if s.GetSessionId() == current {
		parts = append(parts, "this one")
	}
	return strings.Join(append(parts, s.GetSessionId()), " · ")
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// listed is a session in the picker, under the heading of its folder.
type listed struct {
	*webv1.Session
	heading string
}

// byFolder groups the sessions by folder. The folder that here is in comes
// first, then the others by their latest session, then the sessions without a
// folder. Each group keeps the server's order, latest first. A session on
// several folders goes under here if one of them is here, and else under its
// primary one. A server on another machine has other paths, so there nothing
// matches here.
func byFolder(list []*webv1.Session, here string) []listed {
	const none = "no folder"
	groups := map[string][]listed{}
	var order []string // the other folders
	for _, s := range list {
		id, heading := "", none
		if srcs := s.GetSources(); len(srcs) > 0 {
			id, heading = srcs[0].GetId(), printable(srcs[0].GetName())
			for _, src := range srcs {
				if inFolder(here, src.GetId()) {
					id, heading = here, printable(src.GetName())+" (this folder)"
					break
				}
			}
		}
		if id != "" && id != here && groups[id] == nil {
			order = append(order, id)
		}
		if g := groups[id]; g != nil {
			heading = g[0].heading
		}
		groups[id] = append(groups[id], listed{s, heading})
	}
	if len(groups) == 1 && groups[""] != nil {
		for i := range groups[""] {
			groups[""][i].heading = ""
		}
	}
	var out []listed
	if here != "" {
		out = groups[here]
	}
	for _, id := range order {
		out = append(out, groups[id]...)
	}
	return append(out, groups[""]...)
}

// inFolder reports whether dir is folder or inside it. A source that isn't a
// folder has no absolute path as its id.
func inFolder(dir, folder string) bool {
	if dir == "" || !filepath.IsAbs(folder) {
		return false
	}
	rel, err := filepath.Rel(realPath(folder), realPath(dir))
	return err == nil && filepath.IsLocal(rel)
}

// realPath follows links, so /tmp and /private/tmp are one folder on macOS.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// overlay is the list of sessions, with a new one at the top. r and d put a
// command in the input, so deleting takes an Enter of its own. They are left
// out at startup, when there is no input yet.
func (w *switcher) overlay(list []*webv1.Session, startup bool) *overlayModel {
	items := []overlayItem{{Label: "+ new session", Actions: []overlayAction{{Label: "start", Line: "/sessions new"}}}}
	cursor := 0
	for _, s := range byFolder(list, w.here) {
		id := s.GetSessionId()
		acts := []overlayAction{{Label: "open", Line: "/resume " + id}}
		if !startup {
			acts = append(acts,
				overlayAction{Key: "r", Label: "rename", Line: "/sessions rename " + id + " ", Edit: true},
				overlayAction{Key: "d", Label: "delete", Line: "/sessions delete " + id, Edit: true})
		}
		if id == w.current {
			cursor = len(items)
		}
		items = append(items, overlayItem{Group: s.heading, Label: sessionTitle(s.Session), Detail: sessionDetail(s.Session, w.current), Actions: acts})
	}
	o := newOverlay("sessions", items)
	o.move(cursor)
	return o
}

// text is the picker for plain mode.
func (w *switcher) text(list []*webv1.Session) string {
	var b strings.Builder
	heading := ""
	for _, s := range byFolder(list, w.here) {
		if s.heading != heading {
			heading = s.heading
			fmt.Fprintf(&b, "%s\n", heading)
		}
		fmt.Fprintf(&b, "  %-40s  %s\n", sessionTitle(s.Session), sessionDetail(s.Session, w.current))
	}
	if len(list) == 0 {
		b.WriteString("  no sessions\n")
	}
	return b.String() + "  /sessions <id> opens one, and /sessions new starts one\n"
}

// startupPicker asks which session to open, before a mode starts.
type startupPicker struct {
	list *overlayModel
	line string // the chosen command, empty when the user left
}

func (m startupPicker) Init() tea.Cmd { return nil }

func (m startupPicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.list.setWidth(msg.Width)
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC {
			return m, tea.Quit
		}
		if out := m.list.handleKey(msg); out.Dismiss || out.Line != "" {
			m.line = out.Line
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m startupPicker) View() string { return m.list.View() + "\n" }

// chooseSession shows the server's sessions and returns the one the user picks,
// or nil when they leave.
func (w *switcher) chooseSession(ctx context.Context, opts ...tea.ProgramOption) (*hostclient.Session, error) {
	list, err := w.c.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	end, err := tea.NewProgram(startupPicker{list: w.overlay(list, true)}, opts...).Run()
	if err != nil {
		return nil, err
	}
	line := end.(startupPicker).line
	if line == "" {
		return nil, nil
	}
	res, err := w.run(ctx, line)
	return res.next, err
}
