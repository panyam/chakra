package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"connectrpc.com/connect"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"golang.org/x/term"

	"github.com/panyam/chakra/server/hostclient"
)

// connectFlags are the flags that work with --connect. The others set up an
// App, and the server already has its own.
var connectFlags = map[string]bool{
	"connect": true, "token": true, "session": true, "ui": true,
	"notebook-max-lines": true, "stop-key": true, "context-window": true, "no-color": true, "pictures": true, "draw": true,
}

// checkConnectFlags refuses flags that would do nothing. It looks only at typed
// flags. AGENTCHAT_CONFIG in a shell's profile is no reason to refuse.
func checkConnectFlags(fl *pflag.FlagSet, v *viper.Viper) error {
	if v.GetString("connect") == "" {
		if fl.Changed("token") {
			return errors.New("agentchat: --token needs --connect")
		}
		return nil
	}
	var bad []string
	fl.Visit(func(f *pflag.Flag) {
		if !connectFlags[f.Name] {
			bad = append(bad, "--"+f.Name)
		}
	})
	if len(bad) > 0 {
		return fmt.Errorf("agentchat: %s can't be used with --connect, because the server has its own setup", strings.Join(bad, ", "))
	}
	return nil
}

// dial returns a client for the server that --connect names.
func dial(v *viper.Viper) (*hostclient.Client, error) {
	addr := strings.TrimRight(v.GetString("connect"), "/")
	if u, err := url.Parse(addr); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("agentchat: --connect needs an address such as http://localhost:8090, not %q", addr)
	}
	return hostclient.New(addr, hostclient.Options{Token: v.GetString("token"), By: clientLabel}), nil
}

// attach returns the session that --session names. Without it, the TUI and the
// notebook ask which one, and plain mode starts a new one. A nil session means
// the user left the picker.
//
// It asks the server about the session first, so a wrong address, token or id
// is an error now and not a screen that keeps trying.
func attach(ctx context.Context, v *viper.Viper, c *hostclient.Client) (*hostclient.Session, error) {
	addr, id := v.GetString("connect"), v.GetString("session")
	var s *hostclient.Session
	var err error
	switch {
	case id != "":
		s = c.Session(id)
	case wantTUI(v.GetString("ui")):
		s, err = newSwitcher(c, "").chooseSession(ctx)
	default:
		s, err = c.CreateSession(ctx, hostclient.CreateOptions{})
	}
	if err != nil {
		return nil, connectError(addr, "", err)
	}
	if s == nil {
		return nil, nil
	}
	if _, err := s.Status(ctx); err != nil {
		return nil, connectError(addr, s.ID(), err)
	}
	return s, nil
}

// connectError says what to do about a server that didn't take the call.
func connectError(addr, session string, err error) error {
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable:
		return fmt.Errorf("agentchat: no server answers at %s: %w", addr, err)
	case connect.CodeUnauthenticated, connect.CodePermissionDenied:
		return fmt.Errorf("agentchat: %s refused the token. Pass the server's with --token or AGENTCHAT_TOKEN: %w", addr, err)
	case connect.CodeNotFound:
		if session != "" && connect.IsWireError(err) {
			return fmt.Errorf("agentchat: %s has no session %q: %w", addr, session, err)
		}
	case connect.CodeUnimplemented:
		return fmt.Errorf("agentchat: %s isn't a chakra server: %w", addr, err)
	}
	return fmt.Errorf("agentchat: %s: %w", addr, err)
}

// runConnected runs a mode on a server's session, and then on each session the
// user switches to. Leaving only detaches.
func runConnected(ctx context.Context, v *viper.Viper) error {
	c, err := dial(v)
	if err != nil {
		return err
	}
	s, err := attach(ctx, v, c)
	if s == nil || err != nil {
		return err
	}
	m, err := newModeRunner(ctx, v)
	if err != nil {
		return err
	}
	for {
		fmt.Printf("agentchat: attached to session %s. /quit leaves it running.\n", s.ID())
		next, err := m.run(ctx, s, newSwitcher(c, s.ID()))
		if err != nil {
			return err
		}
		if next == nil {
			break
		}
		s = next
	}
	fmt.Printf("\nagentchat: detached. The session keeps running. To come back:\n  agentchat --connect %s --session %s\n", v.GetString("connect"), s.ID())
	return nil
}

// modeRunner runs the --ui mode on one session after another.
type modeRunner struct {
	v         *viper.Viper
	mode      string
	color     bool
	lines     <-chan string // plain mode's input
	draws     *drawings
	interrupt chan os.Signal
}

func newModeRunner(ctx context.Context, v *viper.Viper) (*modeRunner, error) {
	// One color decision (flag, then NO_COLOR, then TERM=dumb) goes to the
	// lipgloss chrome, the event renderer and glamour (issue 1063).
	m := &modeRunner{v: v, mode: uiMode(v.GetString("ui")), color: resolveColorEnabled(v.GetBool("no-color"), os.LookupEnv)}
	applyLipglossProfile(m.color)
	if m.mode == "plain" {
		m.interrupt = make(chan os.Signal, 1)
		signal.Notify(m.interrupt, syscall.SIGINT)
		m.lines = readLines(ctx, os.Stdin)
	}
	// A script that reads the output has no use for pictures.
	if term.IsTerminal(int(os.Stdout.Fd())) {
		var err error
		if m.draws, err = newDrawings(v.GetStringSlice("draw"), findChrome(), lipgloss.HasDarkBackground()); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// fill gives r what this terminal can do. Each session gets its own pictures,
// since the notebook's screen loses them when it closes.
func (m *modeRunner) fill(r *results, files *fileLinks) *results {
	r.files, r.draws = files, m.draws
	if m.draws != nil && m.color {
		r.pics = newPictures(os.Stdout, m.v.GetString("pictures"), os.Getenv, tmuxPassthrough)
	}
	return r
}

// run returns when the user leaves, with the session they switch to, if any.
func (m *modeRunner) run(ctx context.Context, s *hostclient.Session, sessions *switcher) (*hostclient.Session, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	window := m.v.GetInt("context-window")
	files := &fileLinks{s: s, remote: m.v.GetString("connect") != "", secret: m.v.GetString("token") != ""}
	switch m.mode {
	case "tui":
		surface := newTUIObserver(m.color)
		m.fill(surface.results, files)
		l := newLink(ctx, s, surface)
		l.sessions = sessions
		l.stopKey = m.v.GetString("stop-key")
		err := runTUI(l, surface, window)
		return l.next, err
	case "notebook":
		surface := newNBObserver(m.color)
		m.fill(surface.results, files)
		l := newLink(ctx, s, surface)
		l.sessions = sessions
		l.stopKey = m.v.GetString("stop-key")
		err := runNotebook(l, surface, m.v.GetInt("notebook-max-lines"), window)
		return l.next, err
	}
	return plainLoop(ctx, s, sessions, m.lines, os.Stdout, m.color, m.interrupt, m.fill(newResults(m.color), files))
}
