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
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/panyam/chakra/server/hostclient"
)

// connectFlags are the flags that work with --connect. The others set up an
// App, and the server already has its own.
var connectFlags = map[string]bool{
	"connect": true, "token": true, "session": true, "ui": true,
	"notebook-max-lines": true, "context-window": true, "no-color": true,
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

// attach returns the session --connect and --session name, or a new one
// without --session. It asks the server about the session first, so a wrong
// address, token or id is an error now and not a screen that keeps trying.
func attach(ctx context.Context, v *viper.Viper) (*hostclient.Session, error) {
	addr := strings.TrimRight(v.GetString("connect"), "/")
	if u, err := url.Parse(addr); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("agentchat: --connect needs an address such as http://localhost:8090, not %q", addr)
	}
	c := hostclient.New(addr, hostclient.Options{Token: v.GetString("token")})
	s := c.Session(v.GetString("session"))
	if s.ID() == "" {
		created, err := c.CreateSession(ctx, hostclient.CreateOptions{})
		if err != nil {
			return nil, connectError(addr, "", err)
		}
		s = created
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

// runConnected runs a mode on a server's session. Leaving it only detaches.
func runConnected(ctx context.Context, v *viper.Viper) error {
	s, err := attach(ctx, v)
	if err != nil {
		return err
	}
	again := fmt.Sprintf("agentchat --connect %s --session %s", v.GetString("connect"), s.ID())
	fmt.Printf("agentchat: attached to session %s. /quit leaves it running.\n", s.ID())
	if err := runMode(ctx, v, s, ""); err != nil {
		return err
	}
	fmt.Printf("\nagentchat: detached. The session keeps running. To come back:\n  %s\n", again)
	return nil
}

// runMode runs the --ui mode on s until the user leaves. Plain mode prints
// banner first.
func runMode(ctx context.Context, v *viper.Viper, s *hostclient.Session, banner string) error {
	// One color decision (flag, then NO_COLOR, then TERM=dumb) goes to the
	// lipgloss chrome, the event renderer and glamour (issue 1063).
	color := resolveColorEnabled(v.GetBool("no-color"), os.LookupEnv)
	applyLipglossProfile(color)
	window := v.GetInt("context-window")
	switch uiMode(v.GetString("ui")) {
	case "tui":
		surface := newTUIObserver(color)
		return runTUI(newLink(ctx, s, surface), surface, window)
	case "notebook":
		surface := newNBObserver(color)
		return runNotebook(newLink(ctx, s, surface), surface, v.GetInt("notebook-max-lines"), window)
	}
	fmt.Print(banner)
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, syscall.SIGINT)
	return runPlain(ctx, s, os.Stdin, os.Stdout, color, interrupt)
}
