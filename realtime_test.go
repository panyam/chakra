package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/panyam/mcpkit/core"
)

// fakeCall is a session whose server side the test plays by hand.
type fakeCall struct {
	t       *testing.T
	cfg     RealtimeConfig
	events  chan RealtimeEvent
	ended   chan error
	closed  chan struct{}
	once    sync.Once
	mic     chan []byte
	sendErr error

	mu     sync.Mutex
	sent   []string
	played []string
	// stops is what the next Stop returns. Without it, every reply has
	// played to its end.
	stops   []Interruption
	emitted []Event

	res *RealtimeResult
	err error
	// over closes when RunRealtime returns.
	over chan struct{}
}

func (f *fakeCall) Open(_ context.Context, cfg RealtimeConfig) (RealtimeConn, error) {
	f.cfg = cfg
	return f, nil
}

func (f *fakeCall) note(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, fmt.Sprintf(format, args...))
	return f.sendErr
}

func (f *fakeCall) AppendAudio(a []byte) error { return f.note("audio %s", a) }
func (f *fakeCall) RequestReply() error        { return f.note("reply") }
func (f *fakeCall) CancelReply() error         { return f.note("cancel") }
func (f *fakeCall) Truncate(id string, heard time.Duration) error {
	return f.note("truncate %s %v", id, heard)
}
func (f *fakeCall) SendToolResults(results []Message) error {
	for _, m := range results {
		f.note("result %s: %s", m.ToolCallID, m.Text)
	}
	return f.sendErr
}
func (f *fakeCall) Recv() (RealtimeEvent, error) {
	select {
	case ev := <-f.events:
		return ev, nil
	case err := <-f.ended:
		return RealtimeEvent{}, err
	case <-f.closed:
		return RealtimeEvent{}, net.ErrClosed
	}
}
func (f *fakeCall) Close() error { f.once.Do(func() { close(f.closed) }); return nil }

func (f *fakeCall) Play(id string, a []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.played = append(f.played, string(a))
}
func (f *fakeCall) Stop() []Interruption {
	f.mu.Lock()
	defer f.mu.Unlock()
	cut := f.stops
	f.stops = nil
	return cut
}

// startCall runs a session in the background. Call it inside synctest.
func startCall(t *testing.T, cfg RunnerConfig) *fakeCall {
	t.Helper()
	f := &fakeCall{t: t, events: make(chan RealtimeEvent), ended: make(chan error), closed: make(chan struct{}), mic: make(chan []byte), over: make(chan struct{})}
	cfg.Realtime = f
	r, err := NewRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		f.res, f.err = r.RunRealtime(t.Context(), RealtimeRequest{
			Audio: f.mic, Speaker: f, SessionID: "s",
			Emit: func(ev Event) { f.emitted = append(f.emitted, ev) },
		})
		close(f.over)
	}()
	synctest.Wait()
	return f
}

// server plays events and waits until the Runner has dealt with each one.
func (f *fakeCall) server(evs ...RealtimeEvent) {
	for _, ev := range evs {
		f.events <- ev
		synctest.Wait()
	}
}

func (f *fakeCall) hangUp() (*RealtimeResult, error) {
	close(f.mic)
	<-f.over
	return f.res, f.err
}

func (f *fakeCall) wantSent(want ...string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.sent, want) {
		f.t.Errorf("sent %q, want %q", f.sent, want)
	}
	f.sent = nil
}

// kinds lists what was emitted, text included.
func (f *fakeCall) kinds() string {
	var out []string
	for _, ev := range f.emitted {
		k := string(ev.Kind)
		if ev.Kind == EventTurnEnd {
			k += ":" + ev.Result.FinishReason
		}
		out = append(out, k)
	}
	return strings.Join(out, " ")
}

func transcript(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "%s %s: %s", m.ID, m.Role, m.Text)
		for _, c := range m.ToolCalls {
			fmt.Fprintf(&b, " [%s]", c.Name)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func speechStarted() RealtimeEvent { return RealtimeEvent{Kind: RealtimeSpeechStarted} }
func speechStopped(id string) RealtimeEvent {
	return RealtimeEvent{Kind: RealtimeSpeechStopped, ItemID: id}
}
func heardWords(id, text string) RealtimeEvent {
	return RealtimeEvent{Kind: RealtimeHeard, ItemID: id, Text: text}
}

// says is a caller's message whose words arrive at once.
func says(id, text string) []RealtimeEvent {
	return []RealtimeEvent{speechStarted(), speechStopped(id), heardWords(id, text)}
}

func replyAudio(id, a string) RealtimeEvent {
	return RealtimeEvent{Kind: RealtimeReplyAudio, ItemID: id, Audio: []byte(a)}
}

// replies is a whole reply, with text, audio or calls.
func replies(id, text string, tools ...string) []RealtimeEvent {
	evs := []RealtimeEvent{{Kind: RealtimeReplyStarted}}
	if text != "" {
		evs = append(evs, RealtimeEvent{Kind: RealtimeReplyText, ItemID: id, Text: text}, replyAudio(id, text))
	}
	done := RealtimeEvent{Kind: RealtimeReplyDone, Usage: &Usage{InputTokens: 10, OutputTokens: 1}}
	for _, name := range tools {
		done.ToolCalls = append(done.ToolCalls, ToolCall{ID: id + "-" + name, Name: name, Args: core.NewRawJSON([]byte(`{}`))})
	}
	return append(evs, done)
}

// recordingTools has one tool per name, and records the calls that ran. block,
// when set, holds each call until it closes, and slow is how long a tool takes.
type recordingTools struct {
	names []string
	block chan struct{}
	slow  map[string]time.Duration
	// unwind is how long a cancelled call takes to return.
	unwind time.Duration
	mu     sync.Mutex
	ran    []string
}

func (s *recordingTools) Tools(context.Context) ([]core.ToolDef, error) {
	var defs []core.ToolDef
	for _, n := range s.names {
		defs = append(defs, core.ToolDef{Name: n})
	}
	return defs, nil
}

func (s *recordingTools) Call(ctx context.Context, name string, _ map[string]any) (*core.ToolResult, error) {
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	select {
	case <-time.After(s.slow[name]):
	case <-ctx.Done():
		time.Sleep(s.unwind)
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran = append(s.ran, name)
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: name + " ok"}}}, nil
}

func (s *recordingTools) calls() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.ran, " ")
}

func TestRealtimeCallIsRecordedAsTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"lookup"}}
		f := startCall(t, RunnerConfig{Tools: tools, Instructions: "be kind"})
		if f.cfg.Instructions != "be kind" || len(f.cfg.Tools) != 1 {
			t.Errorf("the session opened with %+v", f.cfg)
		}
		f.mic <- []byte("hello")
		f.server(says("u1", "where is it?")...)
		f.server(replies("a1", "Let me look.", "lookup")...)
		f.wantSent("audio hello", "result a1-lookup: lookup ok", "reply")
		f.server(replies("a2", "On its way.")...)
		f.server(says("u2", "thanks")...)
		f.server(replies("a3", "Bye.")...)
		res, err := f.hangUp()
		if err != nil {
			t.Fatal(err)
		}
		want := `s.1 user: where is it?
s.2 assistant: Let me look. [lookup]
s.3 tool: lookup ok
s.4 assistant: On its way.
s.5 user: thanks
s.6 assistant: Bye.
`
		if got := transcript(res.Messages); got != want {
			t.Errorf("recorded:\n%s", got)
		}
		if res.Usage.InputTokens != 30 || strings.Join(f.played, "|") != "Let me look.|On its way.|Bye." {
			t.Errorf("usage %+v, played %q", res.Usage, f.played)
		}
		if got := f.kinds(); got != "turn-begin text-delta step tool-begin tool-end text-delta step turn-end:stop turn-begin text-delta step turn-end:stop" {
			t.Errorf("emitted %s", got)
		}
		first := f.emitted[7].Result
		if transcript(first.Messages) != want[:strings.Index(want, "s.5")] || first.Text != "On its way." || first.Steps != 2 {
			t.Errorf("the first turn: %+v", first)
		}
	})
}

// The model calls a tool before the caller's words are in. The gate has to
// decide with those words, whichever way they go.
func TestRealtimeCallWaitsForTheCallersWords(t *testing.T) {
	for _, c := range []struct{ said, ran string }{{"yes please", "refund"}, {"no, wait", ""}} {
		synctest.Test(t, func(t *testing.T) {
			tools := &recordingTools{names: []string{"refund"}}
			gate := yesGate(t)
			f := startCall(t, RunnerConfig{Tools: tools, ToolMiddleware: []ToolMiddleware{gate.WrapToolCall}, TurnStart: []TurnStartHook{gate.TurnStart()}})
			f.server(says("u1", "yes, that order")...)
			f.server(replies("a1", "Shall I refund it?")...)
			f.server(speechStarted(), speechStopped("u2"))
			f.server(replies("a2", "", "refund")...)
			if got := tools.calls(); got != "" {
				t.Errorf("%q ran before the words arrived", got)
			}
			f.wantSent()
			f.server(heardWords("u2", c.said))
			if got := tools.calls(); got != c.ran {
				t.Errorf("after %q: ran %q, want %q", c.said, got, c.ran)
			}
			f.hangUp()
		})
	}
}

// yesGate allows a call only when the caller's last message has a yes in it.
func yesGate(t *testing.T) *PolicyGate {
	gate, err := NewPolicyGate(PolicyGateConfig{Decider: PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
		return PolicyDecision{Allow: strings.Contains(req.Session.UserText, "yes")}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func TestRealtimeCallWaitsWhileTheCallerSpeaks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"refund"}}
		gate := yesGate(t)
		f := startCall(t, RunnerConfig{Tools: tools, ToolMiddleware: []ToolMiddleware{gate.WrapToolCall}, TurnStart: []TurnStartHook{gate.TurnStart()}})
		f.server(speechStarted(), speechStopped("u1"), RealtimeEvent{Kind: RealtimeReplyStarted})
		f.server(heardWords("u1", "yes"), speechStarted())
		f.server(replies("a1", "", "refund")[1:]...)
		if got := tools.calls(); got != "" {
			t.Errorf("%q ran while the caller was speaking", got)
		}
		f.server(speechStopped("u2"), heardWords("u2", "no, stop"))
		if got := tools.calls(); got != "" {
			t.Errorf("%q ran after a no", got)
		}
		f.hangUp()
	})
}

// With no transcript, the call goes to the gate as if the caller had said
// nothing. An older yes doesn't count.
func TestRealtimeGivesUpOnWordsThatNeverArrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"refund"}}
		gate := yesGate(t)
		f := startCall(t, RunnerConfig{Tools: tools, ToolMiddleware: []ToolMiddleware{gate.WrapToolCall}, TurnStart: []TurnStartHook{gate.TurnStart()}})
		f.server(says("u1", "yes")...)
		f.server(replies("a1", "ok")...)
		f.server(speechStarted(), speechStopped("u2"))
		f.server(replies("a2", "", "refund")...)
		f.sent = nil
		time.Sleep(4900 * time.Millisecond)
		synctest.Wait()
		f.wantSent()
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if len(f.sent) != 2 || !strings.Contains(f.sent[0], "not permitted") || tools.calls() != "" {
			t.Errorf("sent %q, ran %q", f.sent, tools.calls())
		}
		f.server(heardWords("u2", "late words"))
		res, err := f.hangUp()
		if err != nil || !strings.Contains(transcript(res.Messages), "user: late words") {
			t.Errorf("%v\n%s", err, transcript(res.Messages))
		}
	})
}

func TestRealtimeInterruptionStopsTheReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := startCall(t, RunnerConfig{})
		f.server(says("u1", "hi")...)
		f.server(RealtimeEvent{Kind: RealtimeReplyStarted}, RealtimeEvent{Kind: RealtimeReplyText, ItemID: "a1", Text: "I can offer"}, replyAudio("a1", "one"))
		f.stops = []Interruption{{ItemID: "a1", Heard: 1200 * time.Millisecond, Length: 2 * time.Second}}
		f.server(speechStarted(), replyAudio("a1", "two"))
		f.server(RealtimeEvent{Kind: RealtimeReplyDone, Cancelled: true}, speechStopped("u2"), replyAudio("a1", "three"), heardWords("u2", "no"))
		f.server(replies("a2", "Sure.")...)
		f.wantSent("truncate a1 1.2s")
		if got := strings.Join(f.played, "|"); got != "one|Sure." {
			t.Errorf("played %s", got)
		}
		res, err := f.hangUp()
		if err != nil || !reflect.DeepEqual(res.Interruptions, []Interruption{{ItemID: "a1", Heard: 1200 * time.Millisecond, Length: 2 * time.Second}}) {
			t.Errorf("%+v %v", res.Interruptions, err)
		}
		if got := f.kinds(); got != "turn-begin text-delta step turn-end:interrupted turn-begin text-delta step turn-end:stop" {
			t.Errorf("emitted %s", got)
		}
	})
}

// A slow tool finishes after the caller spoke again. Its result goes next to
// the call in the record, and the model speaks about it once.
func TestRealtimeResultOfASlowTool(t *testing.T) {
	for _, c := range []struct {
		name string
		// before plays while the tool runs, and after once it finished.
		before, after []RealtimeEvent
		replyAsked    int
	}{
		{"nobody spoke", nil, nil, 1},
		{"the caller is speaking", []RealtimeEvent{speechStarted()}, append(says("u2", "hello?")[1:], replies("a2", "It's done.")...), 0},
		{"the model answered already", append(says("u2", "hello?"), replies("a2", "One moment.")...), nil, 1},
	} {
		synctest.Test(t, func(t *testing.T) {
			tools := &recordingTools{names: []string{"refund"}, block: make(chan struct{})}
			f := startCall(t, RunnerConfig{Tools: tools})
			f.server(says("u1", "refund it")...)
			f.server(replies("a1", "", "refund")...)
			f.server(c.before...)
			close(tools.block)
			synctest.Wait()
			f.server(c.after...)
			asked := 0
			for _, s := range f.sent {
				if s == "reply" {
					asked++
				}
			}
			if asked != c.replyAsked {
				t.Errorf("%s: asked for a reply %d times, want %d: %q", c.name, asked, c.replyAsked, f.sent)
			}
			res, _ := f.hangUp()
			if got := transcript(res.Messages); !strings.Contains(got, "assistant:  [refund]\ns.3 tool: refund ok\n") {
				t.Errorf("%s: recorded\n%s", c.name, got)
			}
		})
	}
}

// Hanging up lets a running call finish, and a waiting one never starts.
func TestRealtimeHangUpDuringTools(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"refund", "cancel"}, block: make(chan struct{})}
		f := startCall(t, RunnerConfig{Tools: tools})
		f.server(says("u1", "refund it")...)
		f.server(replies("a1", "", "refund")...)
		f.server(speechStarted(), speechStopped("u2"))
		f.server(replies("a2", "", "cancel")...)
		close(f.mic)
		synctest.Wait()
		select {
		case <-f.over:
			t.Error("RunRealtime returned while a tool was running")
		default:
		}
		close(tools.block)
		<-f.over
		if got := tools.calls(); got != "refund" {
			t.Errorf("ran %q", got)
		}
		if got := transcript(f.res.Messages); f.err != nil || !strings.Contains(got, "tool: refund ok") || !strings.Contains(got, "tool: "+callerLeft) {
			t.Errorf("%v\n%s", f.err, got)
		}
	})
}

func TestRealtimeEndings(t *testing.T) {
	dropped := errors.New("connection reset")
	for name, c := range map[string]struct {
		end  func(*fakeCall)
		want string
	}{
		"the server ends it": {func(f *fakeCall) { f.ended <- io.EOF }, ""},
		"the line drops":     {func(f *fakeCall) { f.ended <- dropped }, "connection reset"},
		"the model fails": {func(f *fakeCall) {
			f.server(RealtimeEvent{Kind: RealtimeReplyStarted}, RealtimeEvent{Kind: RealtimeReplyDone, Error: "no quota"})
		}, "no quota"},
		"a send fails with no reason": {func(f *fakeCall) { f.sendErr = errors.New("broken pipe"); f.mic <- []byte("x") }, "sending audio: broken pipe"},
		"a send fails and Recv says why": {func(f *fakeCall) {
			f.sendErr = errors.New("broken pipe")
			f.mic <- []byte("x")
			synctest.Wait()
			f.ended <- dropped
		}, "connection reset"},
	} {
		synctest.Test(t, func(t *testing.T) {
			f := startCall(t, RunnerConfig{})
			f.server(says("u1", "hi")...)
			c.end(f)
			<-f.over
			if c.want == "" && f.err != nil || c.want != "" && (f.err == nil || !strings.Contains(f.err.Error(), c.want)) {
				t.Errorf("%s: %v, want %q", name, f.err, c.want)
			}
			if f.res == nil || transcript(f.res.Messages) != "s.1 user: hi\n" {
				t.Errorf("%s: result %+v", name, f.res)
			}
			if last := f.emitted[len(f.emitted)-1].Kind; (last == EventError) != (c.want != "") {
				t.Errorf("%s: the last event is %s", name, last)
			}
		})
	}
}

func TestRealtimeStopsAModelThatNeverStopsCalling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := startCall(t, RunnerConfig{Tools: &recordingTools{names: []string{"lookup"}}, MaxSteps: 2})
		f.server(says("u1", "hi")...)
		f.server(replies("a1", "", "lookup")...)
		f.server(replies("a2", "", "lookup")...)
		f.server(RealtimeEvent{Kind: RealtimeReplyStarted})
		<-f.over
		if !errors.Is(f.err, ErrMaxSteps) {
			t.Errorf("got %v", f.err)
		}
	})
}

func TestRealtimeWithNoStepLimitKeepsAnswering(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := startCall(t, RunnerConfig{Tools: &recordingTools{names: []string{"lookup"}}, MaxSteps: -1})
		f.server(says("u1", "hi")...)
		f.server(replies("a1", "", "lookup")...)
		f.server(replies("a2", "", "lookup")...)
		synctest.Wait()
		select {
		case <-f.over:
			t.Errorf("the session ended: %v", f.err)
		default:
		}
	})
}

// Every RunnerConfig field is either honored by a session or refused. A new
// field fails this test until someone decides which.
// One reply asks for two tools. The model hears about each when it's done, and
// doesn't answer twice when both are quick.
func TestRealtimeResultsDontWaitForEachOther(t *testing.T) {
	for name, c := range map[string]struct {
		weather, hotels time.Duration
		// early and late are what was sent after a second, and after a minute.
		early, late string
		want        string
	}{
		"one is slow": {
			0, 30 * time.Second,
			"result a1-weather: weather ok|reply", "result a1-hotels: hotels ok|reply",
			"user: both assistant:  [weather] [hotels] tool: weather ok tool: hotels ok assistant: Sunny. assistant: Full.",
		},
		"the first is slow": {
			30 * time.Second, 0,
			"result a1-hotels: hotels ok|reply", "result a1-weather: weather ok|reply",
			"user: both assistant:  [weather] [hotels] tool: weather ok tool: hotels ok assistant: Sunny. assistant: Full.",
		},
		"both are quick": {
			100 * time.Millisecond, 300 * time.Millisecond,
			"result a1-weather: weather ok|result a1-hotels: hotels ok|reply", "",
			"user: both assistant:  [weather] [hotels] tool: weather ok tool: hotels ok assistant: Sunny.",
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			f := startCall(t, RunnerConfig{Tools: &recordingTools{names: []string{"weather", "hotels"}, slow: map[string]time.Duration{"weather": c.weather, "hotels": c.hotels}}})
			sent := func() string {
				synctest.Wait()
				f.mu.Lock()
				defer f.mu.Unlock()
				got := strings.Join(f.sent, "|")
				f.sent = nil
				return got
			}
			f.server(says("u1", "both")...)
			f.server(replies("a1", "", "weather", "hotels")...)
			time.Sleep(time.Second)
			if got := sent(); got != c.early {
				t.Errorf("%s: after a second, sent %q, want %q", name, got, c.early)
			}
			f.server(replies("a2", "Sunny.")...)
			time.Sleep(time.Minute)
			if got := sent(); got != c.late {
				t.Errorf("%s: after a minute, sent %q, want %q", name, got, c.late)
			}
			if c.late != "" {
				f.server(replies("a3", "Full.")...)
			}
			res, err := f.hangUp()
			if err != nil || heardTalk(res.Messages) != c.want {
				t.Errorf("%s: recorded %q, want %q (%v)", name, heardTalk(res.Messages), c.want, err)
			}
			if n := strings.Count(f.kinds(), string(EventTurnEnd)); n != 1 {
				t.Errorf("%s: %d turns, want 1", name, n)
			}
		})
	}
}

// The Runner asks for a reply, and another result comes before that reply
// starts. The reply can't have read it.
func TestRealtimeResultAfterTheReplyWasAskedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := startCall(t, RunnerConfig{Tools: &recordingTools{names: []string{"weather", "hotels"}, slow: map[string]time.Duration{"hotels": 2 * time.Second}}})
		f.server(says("u1", "both")...)
		f.server(replies("a1", "", "weather", "hotels")...)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		f.wantSent("result a1-weather: weather ok", "reply", "result a1-hotels: hotels ok")
		f.server(replies("a2", "Sunny.")...)
		f.wantSent("reply")
		f.server(replies("a3", "Full.")...)
		f.hangUp()
	})
}

func TestRealtimeToolSettings(t *testing.T) {
	tool := func(result ResultTiming, stop bool) RealtimeTool {
		return RealtimeTool{Result: result, StopOnSpeech: stop}
	}
	second, minute := func(*fakeCall) { time.Sleep(time.Second) }, func(*fakeCall) { time.Sleep(time.Minute) }
	plays := func(evs ...RealtimeEvent) func(*fakeCall) { return func(f *fakeCall) { f.server(evs...) } }
	cut := func(f *fakeCall) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stops = []Interruption{{ItemID: "a2", Heard: 2 * time.Second, Length: 4 * time.Second}}
	}
	cancelled := RealtimeEvent{Kind: RealtimeReplyDone, Cancelled: true}
	for name, c := range map[string]struct {
		tool RealtimeTool
		says string
		// steps follow a reply that calls the tool, which takes 30 seconds.
		steps []func(*fakeCall)
		sent  string
		want  string
	}{
		"silent, and the model has answered": {
			tool: tool(ResultSilent, false), says: "Noted.", steps: []func(*fakeCall){minute},
			sent: "result a1-job: job ok",
			want: "user: hi assistant: Noted. [job] tool: job ok",
		},
		"silent, and the caller still waits for an answer": {
			tool: tool(ResultSilent, false), steps: []func(*fakeCall){minute, plays(replies("a2", "Done.")...)},
			sent: "result a1-job: job ok|reply",
			want: "user: hi assistant:  [job] tool: job ok assistant: Done.",
		},
		"silent, and they talked meanwhile": {
			tool: tool(ResultSilent, false), steps: []func(*fakeCall){plays(says("u2", "and?")...), plays(replies("a2", "Yes.")...), minute},
			sent: "result a1-job: job ok",
			want: "user: hi assistant:  [job] tool: job ok user: and? assistant: Yes.",
		},
		"silent, and a new question waits for an answer": {
			tool: tool(ResultSilent, false), says: "Noted.", steps: []func(*fakeCall){second, plays(says("u2", "and?")...), plays(replies("b1", "", "job")...), minute, plays(replies("a2", "Yes.")...)},
			sent: "result a1-job: job ok|result b1-job: job ok|reply",
			want: "user: hi assistant: Noted. [job] tool: job ok user: and? assistant:  [job] tool: job ok assistant: Yes.",
		},
		"urgent, and a reply is about to start": {
			tool: tool(ResultInterrupt, false),
			steps: []func(*fakeCall){
				plays(says("u2", "and?")...), minute, plays(replies("a2", "one")[0], cancelled), plays(replies("a3", "Stop!")...),
			},
			sent: "result a1-job: job ok|cancel|reply",
			want: "user: hi assistant:  [job] tool: job ok user: and? assistant: Stop!",
		},
		"urgent, and the model is talking": {
			tool: tool(ResultInterrupt, false),
			steps: []func(*fakeCall){
				plays(says("u2", "and?")...), plays(replies("a2", "one two three four")[:3]...), cut, minute, plays(cancelled), plays(replies("a3", "Stop!")...),
			},
			sent: "result a1-job: job ok|cancel|truncate a2 2s|reply",
			want: "user: hi assistant:  [job] tool: job ok user: and? assistant: one two / assistant: Stop!",
		},
		"urgent, and the last reply still plays": {
			tool: tool(ResultInterrupt, false),
			steps: []func(*fakeCall){
				plays(says("u2", "and?")...), plays(replies("a2", "one two three four")...), cut, minute, plays(replies("a3", "Stop!")...),
			},
			sent: "result a1-job: job ok|truncate a2 2s|reply",
			want: "user: hi assistant:  [job] tool: job ok user: and? assistant: one two / assistant: Stop!",
		},
		"urgent, and the caller is talking": {
			tool:  tool(ResultInterrupt, false),
			steps: []func(*fakeCall){plays(speechStarted()), minute, plays(speechStopped("u2"), heardWords("u2", "and?")), plays(replies("a2", "Stop!")...)},
			sent:  "result a1-job: job ok",
			want:  "user: hi assistant:  [job] tool: job ok user: and? assistant: Stop!",
		},
		"when idle, and the model is talking": {
			steps: []func(*fakeCall){
				plays(says("u2", "and?")...), plays(replies("a2", "one two")[:3]...), minute, plays(replies("a2", "one two")[3]), plays(replies("a3", "Done.")...),
			},
			sent: "result a1-job: job ok|reply",
			want: "user: hi assistant:  [job] tool: job ok user: and? assistant: one two assistant: Done.",
		},
		"stopped by speech": {
			tool:  tool(ResultWhenIdle, true),
			steps: []func(*fakeCall){plays(speechStarted()), plays(speechStopped("u2"), heardWords("u2", "never mind")), plays(replies("a2", "Okay.")...), minute},
			sent:  "result a1-job: cancelled by user",
			want:  "user: hi assistant:  [job] tool: cancelled by user user: never mind assistant: Okay.",
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			tools := &recordingTools{names: []string{"job"}, slow: map[string]time.Duration{"job": 30 * time.Second}, unwind: 10 * time.Second}
			f := startCall(t, RunnerConfig{Tools: tools, RealtimeTools: map[string]RealtimeTool{"job": c.tool}})
			f.server(says("u1", "hi")...)
			f.server(replies("a1", c.says, "job")...)
			for _, step := range c.steps {
				step(f)
				synctest.Wait()
			}
			sent := strings.Join(f.sent, "|")
			res, err := f.hangUp()
			if err != nil || sent != c.sent {
				t.Errorf("%s: sent %q, want %q (%v)", name, sent, c.sent, err)
			}
			if got := heardTalk(res.Messages); got != c.want {
				t.Errorf("%s: recorded %q, want %q", name, got, c.want)
			}
			last := f.emitted[len(f.emitted)-1]
			if last.Kind != EventTurnEnd || last.Result.FinishReason != "stop" || last.Result.Text == "" {
				t.Errorf("%s: ended with %s %+v", name, last.Kind, last.Result)
			}
			if len(res.Interruptions) != 0 {
				t.Errorf("%s: the caller cut nothing off, got %+v", name, res.Interruptions)
			}
		})
	}
	r, err := NewRunner(RunnerConfig{Realtime: &fakeCall{}, RealtimeTools: map[string]RealtimeTool{"job": {Result: "later"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunRealtime(t.Context(), RealtimeRequest{Audio: make(chan []byte), Speaker: &fakeCall{}}); err == nil || !strings.Contains(err.Error(), `"later"`) {
		t.Errorf("an unknown Result: %v", err)
	}
}

// A call that hasn't started isn't stopped by speech. It may be the thing that
// the caller just said yes to.
func TestRealtimeSpeechDoesntStopAWaitingCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"job"}}
		f := startCall(t, RunnerConfig{Tools: tools, RealtimeTools: map[string]RealtimeTool{"job": {StopOnSpeech: true}}})
		f.server(speechStarted(), speechStopped("u1"))
		f.server(replies("a1", "", "job")...)
		f.server(speechStarted(), speechStopped("u2"), heardWords("u1", "do it"), heardWords("u2", "please"))
		if got := tools.calls(); got != "job" {
			t.Errorf("ran %q", got)
		}
		f.hangUp()
	})
}

// A slow tool keeps the turn open, and the caller can talk all the while.
func TestRealtimeTalkDuringASlowToolIsNotALoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tools := &recordingTools{names: []string{"search"}, block: make(chan struct{})}
		f := startCall(t, RunnerConfig{Tools: tools, MaxSteps: 2})
		f.server(says("u1", "search")...)
		f.server(replies("a1", "", "search")...)
		for i := range 4 {
			f.server(says(fmt.Sprint("more", i), "and?")...)
			f.server(replies(fmt.Sprint("wait", i), "Still looking.")...)
		}
		close(tools.block)
		if res, err := f.hangUp(); err != nil || !strings.Contains(transcript(res.Messages), "search ok") {
			t.Errorf("%v", err)
		}
	})
}

func TestRealtimeDecidesAboutEverySetting(t *testing.T) {
	honored := []string{"Provider", "Realtime", "Tools", "Instructions", "InstructionsFunc", "MaxSteps", "TreeBudget", "TracerProvider", "MeterProvider", "ToolMiddleware", "TurnStart", "RealtimeTools"}
	// These only tune a setting that is refused.
	idle := []string{"MaxFreeRefusals", "MaxReplyRetries", "PreemptGrant"}
	refused := RunnerConfig{
		Selector:   func(context.Context, []Message, []core.ToolDef) ([]core.ToolDef, error) { return nil, nil },
		Generation: GenerationParams{MaxTokens: 1}, Compactor: &SummarizingCompactor{}, StepStages: []StepStage{{}}, Interruptible: true,
		SignalPolicy: AbortOnEscalate, ResponseSchema: core.NewRawJSON([]byte(`{}`)), ResponseGuided: &GuidedDecoding{},
		TurnEnd: []TurnEndHook{nil}, ReplyChecks: []ReplyCheck{nil}, HoldReply: HoldAll,
	}.turnOnly()
	for i := range reflect.TypeFor[RunnerConfig]().NumField() {
		name := reflect.TypeFor[RunnerConfig]().Field(i).Name
		n := 0
		for _, list := range [][]string{honored, idle, refused} {
			if slices.Contains(list, name) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("RunnerConfig.%s is on %d lists, want 1", name, n)
		}
	}
	r, err := NewRunner(RunnerConfig{Realtime: &fakeCall{}, HoldReply: HoldAll})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunRealtime(t.Context(), RealtimeRequest{Audio: make(chan []byte), Speaker: &fakeCall{}}); err == nil || !strings.Contains(err.Error(), "HoldReply") {
		t.Errorf("RunRealtime: %v", err)
	}
	if _, err := r.Run(t.Context(), nil, nil); err == nil {
		t.Error("Run without a Provider: no error")
	}
}

// A session has no way to show the model a hook's notes, so it says so rather
// than drop them.
func TestRealtimeRefusesNotesFromATurnStartHook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := startCall(t, RunnerConfig{TurnStart: []TurnStartHook{{Name: "recall", Run: func(context.Context, TurnStartInfo) ([]Message, error) {
			return []Message{{Role: RoleSystem, Text: "a memory"}}, nil
		}}}})
		f.server(says("u1", "hi")...)
		<-f.over
		if f.err == nil || !strings.Contains(f.err.Error(), "returned messages") {
			t.Errorf("got %v", f.err)
		}
	})
}
