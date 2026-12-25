// Behavior checks for #498, black-box against copilot web's binary. They
// build the example and run it with its base-era flags (-stub, -app-addr,
// -agent-addr). They reach it only over HTTP and through mcpkit's rooms
// (JoinPage, TrustBridges, PageCall.Caller, massrelay.Dial), plus agentweb's
// HostService/CreateSession. The issue gives /login?user=NAME, the cookie,
// <chakra-chat token>, and that rooms.JoinOptions.Subject and WithIdentity
// read the login. No name in package main is used, so any fix compiles.
package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/experimental/ext/rooms"
	"github.com/panyam/mcpkit/experimental/ext/rooms/massrelay"
)

var (
	checkBuildOnce sync.Once
	checkBinary    string
	checkBuildErr  error
)

// checkBuild builds the example in this directory once per test binary.
func checkBuild(t *testing.T) string {
	t.Helper()
	checkBuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "copilot-check")
		if err != nil {
			checkBuildErr = err
			return
		}
		checkBinary = filepath.Join(dir, "copilot-web")
		out, err := exec.Command("go", "build", "-o", checkBinary, ".").CombinedOutput()
		if err != nil {
			checkBuildErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if checkBuildErr != nil {
		t.Fatal(checkBuildErr)
	}
	return checkBinary
}

func checkFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// checkStart runs copilot web on a scripted model and returns the app and
// agent origins once both answer.
func checkStart(t *testing.T) (appURL, agentURL string) {
	t.Helper()
	bin := checkBuild(t)
	appAddr, agentAddr := checkFreeAddr(t), checkFreeAddr(t)
	cmd := exec.Command(bin, "-stub", "-app-addr", appAddr, "-agent-addr", agentAddr)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("copilot web output:\n%s", logs.String())
		}
	})
	appURL, agentURL = "http://"+appAddr, "http://"+agentAddr
	deadline := time.Now().Add(20 * time.Second)
	for _, u := range []string{appURL + "/board.js", agentURL + "/"} {
		for {
			resp, err := http.Get(u)
			if err == nil {
				resp.Body.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("copilot web never answered %s: %v", u, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return appURL, agentURL
}

// checkLogin signs a browser in as user and returns its client, which keeps
// the cookie.
func checkLogin(t *testing.T, appURL, user string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	resp, err := c.Get(appURL + "/login?user=" + user)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		t.Fatalf("/login?user=%s answered %d", user, resp.StatusCode)
	}
	return c
}

var checkChatTag = regexp.MustCompile(`<chakra-chat[^>]*>`)
var checkTokenAttr = regexp.MustCompile(`\stoken="([^"]*)"`)

// checkPageToken loads the board as c and returns the token on <chakra-chat>.
func checkPageToken(t *testing.T, c *http.Client, appURL string) string {
	t.Helper()
	resp, err := c.Get(appURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	tag := checkChatTag.FindString(string(body))
	if tag == "" {
		t.Fatalf("the signed-in board has no <chakra-chat>: %d %.300s", resp.StatusCode, body)
	}
	m := checkTokenAttr.FindStringSubmatch(tag)
	if m == nil || m[1] == "" || m[1] == "{{TOKEN}}" {
		t.Fatalf("<chakra-chat> carries no token: %s", tag)
	}
	return m[1]
}

func checkJoin(t *testing.T, c *http.Client, appURL string) (*http.Response, rooms.JoinResponse) {
	t.Helper()
	resp, err := c.Post(appURL+"/rooms/join", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var jr rooms.JoinResponse
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(resp.Body).Decode(&jr)
	}
	return resp, jr
}

// TestCheckDevLoginGivesThePageAToken: /login?user=alice sets a cookie, and
// the board then hands <chakra-chat> a token.
func TestCheckDevLoginGivesThePageAToken(t *testing.T) {
	appURL, _ := checkStart(t)
	c := checkLogin(t, appURL, "alice")
	u, _ := http.NewRequest("GET", appURL+"/", nil)
	if len(c.Jar.Cookies(u.URL)) == 0 {
		t.Fatal("/login?user=alice set no cookie")
	}
	checkPageToken(t, c, appURL)
}

// TestCheckRoomJoinReadsTheLogin: the room join endpoint refuses a browser
// with no login, and admits a signed-in one.
func TestCheckRoomJoinReadsTheLogin(t *testing.T) {
	appURL, _ := checkStart(t)
	anon := &http.Client{Timeout: 10 * time.Second}
	if resp, _ := checkJoin(t, anon, appURL); resp.StatusCode < 400 {
		t.Errorf("/rooms/join with no login answered %d, want a refusal", resp.StatusCode)
	}
	if resp, jr := checkJoin(t, checkLogin(t, appURL, "alice"), appURL); resp.StatusCode != http.StatusOK || jr.Token == "" {
		t.Errorf("/rooms/join signed in as alice answered %d with token %q", resp.StatusCode, jr.Token)
	}
}

// checkOriginProxy fronts the app origin with a proxy that adds the Origin
// header a browser sends, since the relay refuses a WebSocket with none.
func checkOriginProxy(t *testing.T, appURL string) string {
	t.Helper()
	target, err := url.Parse(appURL)
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	director := rp.Director
	rp.Director = func(r *http.Request) {
		director(r)
		r.Header.Set("Origin", appURL)
	}
	ts := httptest.NewServer(rp)
	t.Cleanup(ts.Close)
	return ts.URL
}

// checkCreateSession creates a copilot session on the agent origin with the
// page's token.
func checkCreateSession(t *testing.T, agentURL, token string) {
	t.Helper()
	req, _ := http.NewRequest("POST", agentURL+"/chakra.web.v1.HostService/CreateSession",
		bytes.NewReader([]byte(`{"profile":"copilot"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CreateSession answered %d: %s", resp.StatusCode, body)
	}
}

// TestCheckAgentActsForItsOwnUser: alice's page joins the board's room and
// lets agents in. Bob and alice each create a copilot session from their own
// board page. A card moved to Done starts the done-check turn, which calls
// the page's read_board. Every read_board that reaches alice's page acts for
// alice, so bob's agent never reaches her page as her.
func TestCheckAgentActsForItsOwnUser(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	appURL, agentURL := checkStart(t)
	alice, bob := checkLogin(t, appURL, "alice"), checkLogin(t, appURL, "bob")
	aliceTok, bobTok := checkPageToken(t, alice, appURL), checkPageToken(t, bob, appURL)

	resp, jr := checkJoin(t, alice, appURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/rooms/join as alice answered %d", resp.StatusCode)
	}
	page, err := rooms.JoinPage(ctx, massrelay.Dial(checkOriginProxy(t, appURL)+jr.RelayURL, jr.Token), jr.Room,
		rooms.TrustBridges(jr.BridgeSubjects...))
	if err != nil {
		t.Fatal(err)
	}
	defer page.Leave()
	var mu sync.Mutex
	var callers []string
	page.RegisterTool(rooms.PageTool{
		Name: "read_board", Description: "Read the board.", ReadOnly: true,
		InputSchema: map[string]any{"type": "object"},
		Execute: func(_ context.Context, call rooms.PageCall) (core.ToolResult, error) {
			mu.Lock()
			callers = append(callers, call.Caller.Subject)
			mu.Unlock()
			return core.ToolResult{Content: []core.Content{{Type: "text", Text: "board version 1\nC2 | Done | Ship v2 | done"}}}, nil
		},
	})
	page.SetAgentsAllowed(true)
	page.Focus()

	checkCreateSession(t, agentURL, bobTok)
	checkCreateSession(t, agentURL, aliceTok)

	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), callers...)
	}
	deadline := time.Now().Add(30 * time.Second)
	for len(seen()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no done-check turn reached alice's read_board")
		}
		_ = page.Emit("card.moved", map[string]string{"card": "C2", "title": "Ship v2", "from": "Doing", "to": "Done"})
		time.Sleep(500 * time.Millisecond)
	}
	time.Sleep(time.Second)
	for _, s := range seen() {
		if s != "alice" {
			t.Errorf("a read_board on alice's page acted for %q, want only alice (all: %q)", s, seen())
			break
		}
	}
}
