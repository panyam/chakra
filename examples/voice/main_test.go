package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func allTasks(t *testing.T) []Task {
	t.Helper()
	tasks, err := loadTasks("")
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func TestExercise(t *testing.T) {
	var out strings.Builder
	if err := runAll(t.Context(), allTasks(t), options{runs: 1, atOnce: 10}, &out); err != nil {
		t.Errorf("%v\n%s", err, out.String())
	}
	cuts := 0
	for _, k := range allTasks(t) {
		for _, l := range k.Lines {
			if l.CutInMs > 0 {
				cuts++
			}
		}
	}
	if got := strings.Count(out.String(), "PASS  cut message"); got != cuts {
		t.Errorf("%d cut messages passed, want %d", got, cuts)
	}
	if !strings.Contains(out.String(), "| all | | 20 of 20 | |") {
		t.Errorf("the summary is wrong:\n%s", out.String())
	}
}

// Each of these breaks a call, and the right check has to notice.
func TestChecksCanFail(t *testing.T) {
	for name, c := range map[string]struct {
		task  string
		spoil func(*Task)
		check string
	}{
		"the caller never agreed": {"17", func(k *Task) { k.Stub.Agreed = []bool{false} }, "order state"},
		"the agent changed the zip": {"17", func(k *Task) {
			c := &k.Stub.Replies[3].Calls[0]
			c.Args = core.NewRawJSON(bytes.Replace(c.Args.Raw(), []byte("78712"), []byte("62112"), 1))
		}, "order state"},
		"the agent hung up early":    {"17", func(k *Task) { k.Stub.Replies = k.Stub.Replies[:3] }, "finished"},
		"the caller waited politely": {"53", func(k *Task) { k.Lines[1].CutInMs = 60_000 }, "interrupted"},
		"the agent misheard the order": {"24", func(k *Task) {
			k.Stub.Replies[0].Calls[0].Args = core.NewRawJSON([]byte(`{"order_id":"#W0000000"}`))
		}, "found the order"},
		"a recording is missing": {"17", func(k *Task) { k.ID = "none" }, "run"},
	} {
		tasks, err := loadTasks(c.task)
		if err != nil {
			t.Fatal(err)
		}
		c.spoil(&tasks[0])
		rep := runTask(t.Context(), tasks[0], "")
		i := slices.IndexFunc(rep.checks, func(k check) bool { return k.name == c.check })
		if i < 0 || rep.checks[i].ok {
			t.Errorf("%s: %q didn't fail: %+v", name, c.check, rep.checks)
		}
	}
}

func TestCallerSpeaksOnTime(t *testing.T) {
	c := newCall([]clip{{audio: bytes.Repeat([]byte{1}, chunkBytes)}, {audio: []byte{2}, cutIn: time.Second}, {audio: []byte{3}}}, 0, time.Minute)
	// spoke steps until the caller says something, and returns when.
	spoke := func() (byte, time.Duration) {
		for {
			chunk, more := c.step()
			if !more {
				return 0, c.now
			}
			if chunk[0] != quiet {
				return chunk[0], c.now
			}
		}
	}
	reply := func(item string, d time.Duration) {
		c.Play(item, make([]byte, d*bytesPerSecond/time.Second))
		c.answered = true
	}
	if b, at := spoke(); b != 1 || at != 50*time.Millisecond {
		t.Fatalf("line 1: %d at %v", b, at)
	}
	reply("a", 5*time.Second)
	if b, at := spoke(); b != 2 || at != 1050*time.Millisecond {
		t.Errorf("the caller cut in with %d at %v, want 1s into the reply", b, at)
	}
	c.Play("queued", make([]byte, 2*bytesPerSecond))
	if got, want := c.Stop(), []agent.Interruption{{ItemID: "a", Heard: time.Second, Length: 5 * time.Second}, {ItemID: "queued", Length: 2 * time.Second}}; !slices.Equal(got, want) {
		t.Errorf("stopped %+v, want %+v", got, want)
	}
	reply("b", 2*time.Second)
	if b, at := spoke(); b != 3 || at != 1050*time.Millisecond+2*time.Second+breath+50*time.Millisecond {
		t.Errorf("line 3: %d at %v", b, at)
	}
	if got := c.Stop(); got != nil {
		t.Errorf("stopped %+v, which had already ended", got)
	}
}

func TestPhoneAudio(t *testing.T) {
	// Values from G.711's µ-law table.
	for in, want := range map[int]byte{0: 0xFF, 32767: 0x80, -32768: 0x00, 1000: 0xCE, -1000: 0x4E} {
		if got := ulaw(in); got != want {
			t.Errorf("ulaw(%d) = %#x, want %#x", in, got, want)
		}
	}
	for _, in := range [][]byte{{1, 2, 3}, {1, 2}} {
		if got, err := readWAV(writeWAV(in)); err != nil || !bytes.Equal(got, in) {
			t.Errorf("read back %v, %v", got, err)
		}
	}
	good := writeWAV([]byte{1, 2})
	pcm := slices.Clone(good)
	pcm[20] = 1
	for name, b := range map[string][]byte{"not a WAV": []byte("hello"), "cut short": good[:len(good)-1], "PCM": pcm, "no audio": good[:38]} {
		if _, err := readWAV(b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestVerdict(t *testing.T) {
	for in, want := range map[string]string{
		"YES": "true  <nil>", "Yes.\n": "true  <nil>", "NO\nAsk them first.": "false Ask them first. <nil>",
		"Yes, but they said no": "error", "": "error",
	} {
		ok, why, err := verdict(in)
		got := fmt.Sprint(ok, " ", why, " ", err)
		if err != nil {
			got = "error"
			if ok {
				t.Errorf("%q: an unclear answer allows the change", in)
			}
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestShortenPauses(t *testing.T) {
	talk, hush := bytes.Repeat([]byte{0x10}, 800), bytes.Repeat([]byte{quiet}, bytesPerSecond)
	got := shortenPauses(slices.Concat(talk, hush, talk, hush[:1600], talk))
	if want := slices.Concat(talk, hush[:maxPause], talk, hush[:1600], talk); !bytes.Equal(got, want) {
		t.Errorf("got %d bytes, want %d", len(got), len(want))
	}
	// Every clip went through it, or the agent would answer half a sentence.
	for _, k := range allTasks(t) {
		for i := range k.Lines {
			raw, err := os.ReadFile(clipPath(k.ID, i))
			if err != nil {
				t.Fatal(err)
			}
			if clip, err := readWAV(raw); err != nil || len(shortenPauses(clip)) != len(clip) {
				t.Errorf("%s has a long pause, or %v", clipPath(k.ID, i), err)
			}
		}
	}
}

// The judge has to know where the caller stopped listening.
func TestConsentSeesOnlyWhatWasHeard(t *testing.T) {
	var talk string
	c := &consent{facts: func() string { return "" }, judge: func(_ context.Context, _, said string, _ agent.ToolCall) (bool, string, error) {
		talk = said
		return true, "", nil
	}}
	if _, err := c.hear().Run(t.Context(), agent.TurnStartInfo{History: []agent.Message{
		{Role: agent.RoleUser, Text: "return it"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{Name: "look"}}},
		{Role: agent.RoleTool, Text: "{}"},
		{Role: agent.RoleAssistant, Text: "I can return it for", Interrupted: true},
		{Role: agent.RoleUser, Text: "yes"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.decide(t.Context(), agent.PolicyRequest{}); err != nil {
		t.Fatal(err)
	}
	if want := "Caller: return it\nAgent: I can return it for [cut off]\nCaller: yes\n"; talk != want {
		t.Errorf("the judge saw %q, want %q", talk, want)
	}
}
