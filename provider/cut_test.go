package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// The ways a server can stop in the middle of a reply.
const (
	hangUp   = "closes the connection"
	resets   = "resets the connection"
	endsHere = "ends the response"
)

// replying answers the nth request with the nth body, and stops as how says. The
// last body answers every later request too, and ends normally.
func replying(t *testing.T, how string, bodies ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		n := min(int(calls.Add(1)), len(bodies))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, bodies[n-1])
		w.(http.Flusher).Flush()
		if n == len(bodies) || how == endsHere {
			return
		}
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if how == resets {
			time.Sleep(50 * time.Millisecond) // a reset drops bytes the client hasn't read
			c.(*net.TCPConn).SetLinger(0)
		}
		c.Close()
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// wire is how one API writes the word "half" and then a finish.
type wire struct {
	build        func(url string) (agent.Provider, error)
	half, finish string
}

var wires = map[string]wire{
	"openai": {
		func(url string) (agent.Provider, error) {
			return NewOpenAI(OpenAIConfig{BaseURL: url, Model: "m", APIKey: "k"})
		},
		chunk("half"),
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
	},
	"anthropic": {
		func(url string) (agent.Provider, error) {
			return NewAnthropic(AnthropicConfig{BaseURL: url, Model: "m", APIKey: "k"})
		},
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"half\"}}\n\n",
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\ndata: {\"type\":\"message_stop\"}\n\n",
	},
	"gemini": {
		func(url string) (agent.Provider, error) {
			return NewGemini(GeminiConfig{BaseURL: url, Model: "m", APIKey: "k"})
		},
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"half\"}]}}]}\n\n",
		"data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n",
	},
	"responses": {
		func(url string) (agent.Provider, error) {
			return NewResponses(ResponsesConfig{BaseURL: url, Model: "m", APIKey: "k"})
		},
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"}\n\n",
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[]}}\n\n",
	},
}

func TestABrokenConnectionIsACutReply(t *testing.T) {
	for name, w := range wires {
		for _, how := range []string{hangUp, resets} {
			t.Run(name+" "+how, func(t *testing.T) {
				srv, _ := replying(t, how, w.half, w.half+w.finish)
				p, err := w.build(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				text, err := readAll(t, p)
				if text != "half" || !errors.Is(err, agent.ErrReplyCut) {
					t.Errorf("read %q, %v, want half and ErrReplyCut", text, err)
				}
				if err != nil && !TransportErrorText(err.Error()) {
					t.Errorf("TransportErrorText misses %q", err)
				}
				if text, err = readAll(t, p); text != "half" || err != nil {
					t.Errorf("a whole reply gave %q, %v", text, err)
				}
			})
		}
	}
}

func TestACutBodyWithoutStreaming(t *testing.T) {
	for name, w := range wires {
		for body, cut := range map[string]bool{`{"a": "ha`: true, "": true, `nonsense`: false} {
			t.Run(fmt.Sprintf("%s %q", name, body), func(t *testing.T) {
				srv, _ := replying(t, endsHere, body)
				p, err := w.build(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				_, err = p.Generate(t.Context(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
				if err == nil || errors.Is(err, agent.ErrReplyCut) != cut {
					t.Errorf("err = %v, want ErrReplyCut to be %v", err, cut)
				}
			})
		}
	}
}

// A caller that stops a reply hasn't lost its connection.
func TestAStoppedReplyIsNotACutOne(t *testing.T) {
	srv := pausing(t, 0, false, chunk("half"))
	slow, err := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, Model: "m", APIKey: "k", HTTPClient: &http.Client{Timeout: 200 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	if text, err := readAll(t, slow); text != "half" || err == nil || errors.Is(err, agent.ErrReplyCut) {
		t.Errorf("the client's own limit: %q, %v", text, err)
	}
	p, err := wires["openai"].build(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	s, err := p.Stream(ctx, agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Recv()
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := s.Recv(); !errors.Is(err, context.Canceled) || errors.Is(err, agent.ErrReplyCut) {
		t.Errorf("a cancel: %v", err)
	}
}

func turn(t *testing.T, p agent.Provider, tools agent.ToolSource) (*agent.TurnResult, error) {
	t.Helper()
	r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	return r.Run(t.Context(), []agent.Message{{Role: agent.RoleUser, Text: "hi"}}, func(agent.Event) {})
}

func lookTool(ran *int) agent.ToolSource {
	tools := agent.NewFuncSource()
	tools.AddToolFunc(core.ToolDef{Name: "look", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, map[string]any) (*core.ToolResult, error) {
			*ran++
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "seen"}}}, nil
		})
	return tools
}

const callLook = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"look\",\"arguments\":\"\"}}]}}]}\n\n"

// The issue's case, over a real connection: step 2 breaks halfway, and the turn
// ends with step 1 still in it.
func TestATurnSurvivesABrokenConnection(t *testing.T) {
	w := wires["openai"]
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls++
		rw.Header().Set("Content-Type", "text/event-stream")
		switch calls {
		case 1:
			fmt.Fprint(rw, callLook+strings.Replace(w.finish, "stop", "tool_calls", 1))
		case 2:
			fmt.Fprint(rw, w.half)
			rw.(http.Flusher).Flush()
			c, _, _ := rw.(http.Hijacker).Hijack()
			c.Close()
		default:
			if !strings.Contains(string(body), "seen") {
				t.Errorf("the retry lost step 1: %s", body)
			}
			fmt.Fprint(rw, chunk("whole")+w.finish)
		}
	}))
	t.Cleanup(srv.Close)
	p, err := w.build(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	res, err := turn(t, p, lookTool(&ran))
	if err != nil || res.Text != "whole" || res.Steps != 2 || ran != 1 || calls != 3 {
		t.Errorf("%+v %v after %d calls, and look ran %d times", res, err, calls, ran)
	}
}

// Failover benches a primary that broke off, so the retry goes to the backup.
func TestTheRetryGoesToTheBackup(t *testing.T) {
	w := wires["openai"]
	primary, primaryCalls := replying(t, hangUp, w.half, w.half, w.half)
	backup, _ := replying(t, endsHere, chunk("from the backup")+w.finish)
	a, _ := w.build(primary.URL)
	b, _ := w.build(backup.URL)
	f, err := NewFailover(FailoverConfig{Primary: a, Backup: b})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := turn(t, f, nil); err != nil || res.Text != "from the backup" || primaryCalls.Load() != 1 {
		t.Errorf("%+v %v after %d calls to the primary", res, err, primaryCalls.Load())
	}
}

func TestAStreamThatEndsWithoutAFinishIsACutReply(t *testing.T) {
	for name, w := range wires {
		t.Run(name, func(t *testing.T) {
			srv, _ := replying(t, endsHere, w.half, w.half[:len(w.half)-10], "", w.half+w.finish)
			p, err := w.build(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"half", "", ""} {
				if text, err := readAll(t, p); text != want || !errors.Is(err, agent.ErrReplyCut) {
					t.Errorf("read %q, %v, want %q and ErrReplyCut", text, err, want)
				}
			}
			if text, err := readAll(t, p); text != "half" || err != nil {
				t.Errorf("a whole reply gave %q, %v", text, err)
			}
		})
	}
}

// Some OpenAI-style servers send only one of the two markers.
func TestEitherMarkerFinishesAnOpenAIReply(t *testing.T) {
	w := wires["openai"]
	for _, finish := range []string{w.finish, "data: [DONE]\n\n", strings.TrimSpace(w.finish)} {
		srv, _ := replying(t, endsHere, w.half+finish)
		p, err := w.build(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if text, err := readAll(t, p); text != "half" || err != nil {
			t.Errorf("after %q: %q, %v", finish, text, err)
		}
	}
}

// The stream ended after the tool's name and before its arguments. The call
// used to run with none.
func TestACutToolCallDoesNotRun(t *testing.T) {
	w := wires["openai"]
	srv, calls := replying(t, endsHere, callLook, chunk("whole")+w.finish)
	p, err := w.build(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	if res, err := turn(t, p, lookTool(&ran)); err != nil || res.Text != "whole" || ran != 0 || calls.Load() != 2 {
		t.Errorf("%+v %v after %d calls, and look ran %d times", res, err, calls.Load(), ran)
	}
}

func TestAnErrorSentPartwayFailsTheTurn(t *testing.T) {
	for name, event := range map[string]string{
		"openai":        `{"error":{"message":"overloaded","type":"server_error"}}`,
		"openai string": `{"error":"overloaded"}`,
		"gemini":        `{"error":{"code":503,"message":"overloaded","status":"UNAVAILABLE"}}`,
		"anthropic":     `{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`,
		"responses":     `{"type":"error","code":"server_error","message":"overloaded"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := wires[strings.Fields(name)[0]]
			srv, calls := replying(t, endsHere, w.half+"data: "+event+"\n\n", w.half+w.finish)
			p, err := w.build(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := turn(t, p, nil); err == nil || !strings.HasSuffix(err.Error(), "overloaded") || calls.Load() != 1 {
				t.Errorf("%v after %d calls, want the server's error after one", err, calls.Load())
			}
		})
	}
}

// Some servers write "error": null in every event.
func TestANullErrorIsNoError(t *testing.T) {
	w := wires["openai"]
	srv, _ := replying(t, endsHere, strings.Replace(w.half, `{"choices"`, `{"error":null,"choices"`, 1)+w.finish)
	p, err := w.build(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := readAll(t, p); text != "half" || err != nil {
		t.Errorf("%q, %v", text, err)
	}
}
