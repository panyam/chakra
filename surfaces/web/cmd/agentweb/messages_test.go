package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/chakra/surfaces/web"
)

// teamModel is a model endpoint for sessions that work together. A user who
// says "finish, then tell <id>" gets a message_session call. A session that
// was told the fix is in starts its next step.
type teamModel struct {
	*httptest.Server
	down atomic.Bool
	mu   sync.Mutex
	// nextSteps are the requests that started a next step.
	nextSteps []string
}

func newTeamModel(t *testing.T) *teamModel {
	m := &teamModel{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.down.Load() {
			http.Error(w, `{"error":{"message":"down"}}`, http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		said := fmt.Sprint(last.Content)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(chunk string) { fmt.Fprintf(w, "data: %s\n\n", chunk) }
		if _, to, ok := strings.Cut(said, "finish, then tell "); ok && last.Role == "user" {
			args, _ := json.Marshal(map[string]string{"session_id": to, "text": "the fix is in"})
			quoted, _ := json.Marshal(string(args))
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"message_session","arguments":` + string(quoted) + `}}]}}]}`)
			send(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
		} else {
			answer := "ok"
			if last.Role == "system" && strings.Contains(said, "the fix is in") {
				answer = "starting the next step"
				m.mu.Lock()
				m.nextSteps = append(m.nextSteps, said)
				m.mu.Unlock()
			}
			send(`{"choices":[{"delta":{"content":"` + answer + `"}}]}`)
			send(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
		}
		send("[DONE]")
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *teamModel) steps() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.nextSteps)
}

// messagingServer is agentweb's manager with chat and coding sessions over a
// SQLite file.
func messagingServer(t *testing.T, model *teamModel, db, state, root string) (*web.SessionManager, agent.RunStore) {
	t.Helper()
	st, err := surfaces.RunStoreFromSpec("sqlite://" + db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`{"approval": {"mode": "allow"}, "connections": {"active": "local", "connections": {"local": {"type": "lmstudio", "baseUrl": %q, "model": "m"}}}}`, model.URL)
	opts := appOptions{configPath: writeConfig(t, cfg), store: st, noCheckpoint: true}
	mgr := newSessionManager(&opts)
	dir := t.TempDir()
	for name, body := range map[string]string{"config.json": cfg, "workspace.json": `{}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prof, err := codingProfile(codingOptions{dir: dir, workspace: []string{root}, stateDir: state, store: st, sessions: mgr, spec: opts.spec(nil)})
	if err != nil {
		t.Fatal(err)
	}
	web.NewHostServiceWithSessions(mgr, web.WithProfile(prof))
	t.Cleanup(mgr.CloseAll)
	return mgr, st
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// answered reports whether the stored run of session id has the next step.
func answered(t *testing.T, mgr *web.SessionManager, st agent.RunStore, id string) bool {
	t.Helper()
	if _, ok := mgr.Get(context.Background(), id); !ok {
		t.Fatalf("session %s is gone", id)
	}
	resp, err := st.LoadRun(context.Background(), agent.LoadRunRequest{RunID: id})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range resp.Run.Messages {
		if m.Role == agent.RoleAssistant && m.Text == "starting the next step" {
			return true
		}
	}
	return false
}

// #736's exercise. B is idle, A finishes a task and tells it, and B starts
// its next step. B is in the same product once, and in another one once.
func TestAFinishedSessionStartsAnIdleOne(t *testing.T) {
	ctx := context.Background()
	for _, product := range []string{"chat", "coding"} {
		t.Run(product, func(t *testing.T) {
			model := newTeamModel(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			mgr, st := messagingServer(t, model, filepath.Join(t.TempDir(), "s.db"), t.TempDir(), root)
			a, _, err := mgr.Create(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var b string
			if product == "chat" {
				b, _, err = mgr.Create(ctx)
			} else {
				b, err = mgr.CreateProfile(ctx, product)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.Submit(ctx, web.SubmitRequest{SessionID: a, Input: "finish, then tell " + b}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "B's next step", func() bool { return answered(t, mgr, st, b) })
			if n := model.steps(); n != 1 {
				t.Errorf("B started %d next steps, want 1", n)
			}
		})
	}
}

// B's model is down when the message comes, and then the server restarts.
// Opening B again gives it the message, once.
func TestAMessageWaitsAcrossARestart(t *testing.T) {
	ctx := context.Background()
	model := newTeamModel(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, state := filepath.Join(t.TempDir(), "s.db"), t.TempDir()
	mgr, st := messagingServer(t, model, db, state, root)
	b, err := mgr.CreateProfile(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := mgr.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	model.down.Store(true)
	if _, err := mgr.SendMessage(ctx, a, b, host.SessionMessage{Text: "the fix is in"}); err != nil {
		t.Fatal(err)
	}
	mgr.CloseAll()
	model.down.Store(false)

	for range 2 { // the second restart finds it read
		mgr, st = messagingServer(t, model, db, state, root)
		waitFor(t, "B's next step", func() bool { return answered(t, mgr, st, b) })
		time.Sleep(100 * time.Millisecond)
		mgr.CloseAll()
	}
	if n := model.steps(); n != 1 {
		t.Errorf("B started %d next steps, want 1", n)
	}
}
