// Probe boardpage is alice's browser page on copilot's board, for #498's
// spec. It joins the board's room as alice's page does and offers read_board.
// Bob and alice each create a copilot session. Then a card moves to Done, so
// the done-check turn of a session calls read_board. The probe prints whom
// each call acted for, one name per line. It reaches copilot only over HTTP
// and mcpkit's rooms.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"sync"
	"time"

	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/experimental/ext/rooms"
	"github.com/panyam/mcpkit/experimental/ext/rooms/massrelay"
)

var token = regexp.MustCompile(`<chakra-chat[^>]*\stoken="([^"]+)"`)

// login signs a browser in as user, and returns it with the token its board
// page has.
func login(app, user string) (*http.Client, string) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	for _, path := range []string{"/login?user=" + user, "/"} {
		resp, err := c.Get(app + path)
		if err != nil {
			log.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if m := token.FindSubmatch(body); path == "/" && m != nil {
			return c, string(m[1])
		}
	}
	log.Fatalf("%s's board page has no token", user)
	return nil, ""
}

func main() {
	app := flag.String("app", "", "the board's origin")
	agent := flag.String("agent", "", "the agent's origin")
	flag.Parse()
	alice, aliceToken := login(*app, "alice")
	_, bobToken := login(*app, "bob")

	resp, err := alice.Post(*app+"/rooms/join", "application/json", nil)
	if err != nil {
		log.Fatal(err)
	}
	var jr rooms.JoinResponse
	if err := json.NewDecoder(resp.Body).Decode(&jr); err != nil {
		log.Fatalf("/rooms/join as alice answers %d: %v", resp.StatusCode, err)
	}
	// The relay refuses a WebSocket with no Origin, and a browser sends one.
	target, err := url.Parse(*app)
	if err != nil {
		log.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	direct := proxy.Director
	proxy.Director = func(r *http.Request) {
		direct(r)
		r.Header.Set("Origin", *app)
	}
	relay := httptest.NewServer(proxy)
	page, err := rooms.JoinPage(context.Background(), massrelay.Dial(relay.URL+jr.RelayURL, jr.Token), jr.Room,
		rooms.TrustBridges(jr.BridgeSubjects...))
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	calls := 0
	page.RegisterTool(rooms.PageTool{
		Name: "read_board", Description: "Read the board.", ReadOnly: true,
		InputSchema: map[string]any{"type": "object"},
		Execute: func(_ context.Context, call rooms.PageCall) (core.ToolResult, error) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			fmt.Println(call.Caller.Subject)
			return core.ToolResult{Content: []core.Content{{Type: "text", Text: "board version 1\nC2 | Done | Ship v2 | done"}}}, nil
		},
	})
	page.SetAgentsAllowed(true)
	page.Focus()

	for _, tok := range []string{bobToken, aliceToken} {
		// Older trees call the field profile, and later ones product.
		req, _ := http.NewRequest("POST", *agent+"/chakra.web.v1.HostService/CreateSession", bytes.NewReader([]byte(`{"profile":"copilot","product":"copilot"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			log.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			log.Fatalf("CreateSession answers %d: %s", resp.StatusCode, body)
		}
	}
	for range 60 {
		page.Emit("card.moved", map[string]string{"card": "C2", "title": "Ship v2", "from": "Doing", "to": "Done"})
		time.Sleep(500 * time.Millisecond)
		mu.Lock()
		n := calls
		mu.Unlock()
		if n > 0 {
			// Give the other session's agent time to call too.
			time.Sleep(time.Second)
			mu.Lock()
			return
		}
	}
	log.Fatal("no done-check turn called alice's read_board")
}
