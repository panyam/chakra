package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"strings"
	"time"
)

// #498: copilot's board signs each browser in, and each session's agent acts
// for its own user.

const (
	q498Login = "copilot: `/login?user=NAME` sets a cookie."
	q498Token = "The page passes a token to `<chakra-chat token>`."
	q498Same  = "`WithIdentity` and `rooms.JoinOptions.Subject` read the same login."
	q498Drop  = "The bridge drops `WithLocalSubject`."
	q498Own   = "For each session's agent to act for its own user, the agent's MCP connection to the app's `/mcp` has to carry that user's claims."
)

// copilot is a running copilot web, on a scripted model.
type copilot struct {
	lab        *Lab
	app, agent string
}

func startCopilot(l *Lab) (*copilot, error) {
	bin, err := l.Bin("copilot-web", "examples/agents/copilot/web", ".")
	if err != nil {
		return nil, err
	}
	app, err := l.Addr()
	if err != nil {
		return nil, err
	}
	agent, err := l.Addr()
	if err != nil {
		return nil, err
	}
	if _, err := l.Start("http://"+agent+"/", bin, "-stub", "-app-addr", app, "-agent-addr", agent); err != nil {
		return nil, err
	}
	c := &copilot{lab: l, app: "http://" + app, agent: "http://" + agent}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := l.Get(c.app + "/board.js"); err == nil {
			return c, nil
		} else if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// browser is an HTTP client that keeps cookies, signed in as user unless
// user is "".
func (c *copilot) browser(user string) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	b := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	if user == "" {
		return b, nil
	}
	resp, err := b.Get(c.app + "/login?user=" + user)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("/login?user=%s answers %d", user, resp.StatusCode)
	}
	return b, nil
}

var chatToken = regexp.MustCompile(`<chakra-chat[^>]*\stoken="([^"]*)"`)

// token is the one the board page gives <chakra-chat> in browser b.
func (c *copilot) token(b *http.Client) (string, error) {
	resp, err := b.Get(c.app + "/")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	page, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	m := chatToken.FindSubmatch(page)
	if m == nil || len(m[1]) == 0 || strings.Contains(string(m[1]), "{{") {
		return "", fmt.Errorf("the signed-in board gives <chakra-chat> no token")
	}
	return string(m[1]), nil
}

// createSession sends the product under both of its names. The task's own trees
// call the field profile, later ones call it product (#674), and a server
// ignores a field it doesn't know.
func (c *copilot) createSession(header ...string) (Reply, error) {
	return c.lab.Post(c.agent+"/chakra.web.v1.HostService/CreateSession", map[string]string{"profile": "copilot", "product": "copilot"}, header...)
}

var spec498 = Spec{
	Issue: 498,
	Cases: []Case{
		{
			ID:     "login-sets-a-cookie",
			Source: Issue(q498Login),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				b, err := c.browser("alice")
				if err != nil {
					return err
				}
				req, err := http.NewRequest("GET", c.app+"/", nil)
				if err != nil {
					return err
				}
				if len(b.Jar.Cookies(req.URL)) == 0 {
					return fmt.Errorf("/login?user=alice sets no cookie")
				}
				return nil
			},
		},
		{
			ID:     "page-token-creates-a-session",
			Source: Issue(q498Token),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				b, err := c.browser("alice")
				if err != nil {
					return err
				}
				tok, err := c.token(b)
				if err != nil {
					return err
				}
				r, err := c.createSession("Authorization", "Bearer "+tok)
				if err == nil && r.Status != http.StatusOK {
					err = fmt.Errorf("CreateSession with the page's token answers %d: %s", r.Status, r.Body)
				}
				return err
			},
		},
		{
			ID:     "agent-refuses-no-login",
			Source: Issue(q498Same),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				for _, header := range [][]string{nil, {"Authorization", "Bearer made-up"}} {
					r, err := c.createSession(header...)
					if err != nil {
						return err
					}
					if r.Status < 400 {
						return fmt.Errorf("CreateSession with headers %q answers %d", header, r.Status)
					}
				}
				return nil
			},
		},
		{
			ID:     "room-join-reads-the-login",
			Source: Issue(q498Same),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				for _, user := range []string{"", "alice"} {
					b, err := c.browser(user)
					if err != nil {
						return err
					}
					resp, err := b.Post(c.app+"/rooms/join", "application/json", nil)
					if err != nil {
						return err
					}
					resp.Body.Close()
					if ok := resp.StatusCode == http.StatusOK; ok != (user != "") {
						return fmt.Errorf("/rooms/join as %q answers %d", user, resp.StatusCode)
					}
				}
				return nil
			},
		},
		{
			ID:     "bridge-refuses-no-user",
			Source: Issue(q498Drop),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				r, err := l.Post(c.app+"/mcp", map[string]any{
					"jsonrpc": "2.0", "id": 1, "method": "initialize",
					"params": map[string]any{
						"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
						"clientInfo": map[string]any{"name": "spec", "version": "1"},
					},
				}, "Accept", "application/json, text/event-stream")
				if err == nil && r.Status != http.StatusUnauthorized {
					err = fmt.Errorf("/mcp with no credential answers %d, want 401", r.Status)
				}
				return err
			},
		},
		{
			ID:     "agent-acts-for-its-own-user",
			Source: Issue(q498Own),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				bin, err := l.Probe("boardpage", "examples/agents/copilot/web")
				if err != nil {
					return err
				}
				r, err := l.Command(".", nil, bin, "-app", c.app, "-agent", c.agent)
				if err != nil {
					return err
				}
				if r.Exit != 0 {
					return fmt.Errorf("alice's page: %s", lastLine(r.Out))
				}
				for _, who := range strings.Fields(r.Out) {
					if who != "alice" {
						return fmt.Errorf("an agent acts for %q on alice's page", who)
					}
				}
				return nil
			},
		},
		{
			ID:     "board-script-needs-no-login",
			Source: Guard("the board's script is a static file"),
			Do: func(l *Lab) error {
				c, err := startCopilot(l)
				if err != nil {
					return err
				}
				r, err := l.Get(c.app + "/board.js")
				if err == nil && r.Status != http.StatusOK {
					err = fmt.Errorf("/board.js answers %d", r.Status)
				}
				return err
			},
		},
	},
}
