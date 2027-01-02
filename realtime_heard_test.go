package agent

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestHeardText(t *testing.T) {
	const s = time.Second
	for _, c := range []struct {
		text          string
		heard, length time.Duration
		want          string
	}{
		{"one two three four", 0, 4 * s, ""},
		{"one two three four", 2 * s, 4 * s, "one two"},
		{"one two three four", 4 * s, 4 * s, "one two three four"},
		{"one two three four", 5 * s, 4 * s, "one two three four"},
		// Halfway through a word, the word isn't heard.
		{"wonderful", 3 * s, 4 * s, ""},
		// "1917" takes as long to say as 24 letters.
		{"that is 1917 dollars", 2 * s, 4 * s, "that is"},
		{"first part\n\nsecond part", 2 * s, 4 * s, "first part"},
		{"您的退款已经处理", 2 * s, 4 * s, "您的退款"},
		{"", s, 4 * s, ""},
	} {
		if got := heardText(c.text, c.heard, c.length); got != c.want {
			t.Errorf("%v of %v of %q: %q, want %q", c.heard, c.length, c.text, got, c.want)
		}
	}
}

func TestRealtimeKeepsOnlyWhatWasHeard(t *testing.T) {
	cut := func(id string, heard, length int) Interruption {
		return Interruption{ItemID: id, Heard: time.Duration(heard) * time.Second, Length: time.Duration(length) * time.Second}
	}
	text := func(id, text string) []RealtimeEvent {
		return []RealtimeEvent{{Kind: RealtimeReplyText, ItemID: id, Text: text}, replyAudio(id, text)}
	}
	started := []RealtimeEvent{{Kind: RealtimeReplyStarted}}
	done := func(cancelled bool) RealtimeEvent {
		return RealtimeEvent{Kind: RealtimeReplyDone, Cancelled: cancelled}
	}
	join := func(parts ...[]RealtimeEvent) (all []RealtimeEvent) {
		for _, p := range parts {
			all = append(all, p...)
		}
		return all
	}
	for name, c := range map[string]struct {
		before []RealtimeEvent
		stops  []Interruption
		// after comes once the caller began to speak. Nil means they hang up
		// instead.
		after []RealtimeEvent
		// want is the first turn after the caller's "hi". A cut message ends
		// in " /".
		want, sent, finish, answer string
	}{
		"the reply is complete and still playing": {
			before: replies("a1", "I can refund it, minus a fee. Shall I?"),
			stops:  []Interruption{cut("a1", 2, 5)}, after: []RealtimeEvent{speechStopped("u2")},
			want: "assistant: I can refund it, /", sent: "truncate a1 2s", finish: "interrupted", answer: "I can refund it,",
		},
		"the reply played to its end": {
			before: replies("a1", "Shall I?"), after: []RealtimeEvent{speechStopped("u2")},
			want: "assistant: Shall I?", finish: "stop", answer: "Shall I?",
		},
		"the model is still talking": {
			before: join(started, text("a1", "one two three four")),
			stops:  []Interruption{cut("a1", 2, 4)},
			after:  join(text("a1", " five"), []RealtimeEvent{done(true), speechStopped("u2")}),
			want:   "assistant: one two /", sent: "truncate a1 2s", finish: "interrupted", answer: "one two",
		},
		"the audio so far has played, and there was more to come": {
			before: join(started, text("a1", "one two")),
			after:  join(text("a1", " three"), []RealtimeEvent{done(true), speechStopped("u2")}),
			want:   "assistant: one two /", sent: "truncate a1 0s", finish: "interrupted", answer: "one two",
		},
		"another reply is queued behind it": {
			before: join(replies("a1", "one two three four", "lookup"), replies("a2", "It is on its way.")),
			stops:  []Interruption{cut("a1", 2, 4), cut("a2", 0, 3)}, after: []RealtimeEvent{speechStopped("u2")},
			want: "assistant: one two [lookup] / tool: lookup ok", sent: "result a1-lookup: lookup ok|reply|truncate a1 2s|truncate a2 0s", finish: "interrupted",
		},
		"the reply has two messages": {
			before: join(started, text("a1", "one two"), text("a2", "\n\nthree four"), []RealtimeEvent{done(false)}),
			stops:  []Interruption{cut("a2", 3, 5)}, after: []RealtimeEvent{speechStopped("u2")},
			want: "assistant: one two\n\nthree /", sent: "truncate a2 3s", finish: "interrupted", answer: "one two\n\nthree",
		},
		"nothing of it was heard": {
			before: replies("a1", "one two"),
			stops:  []Interruption{cut("a1", 0, 2)}, after: []RealtimeEvent{speechStopped("u2")},
			want: "", sent: "truncate a1 0s", finish: "interrupted",
		},
		"the words came and the sound didn't yet": {
			before: join(started, []RealtimeEvent{{Kind: RealtimeReplyText, ItemID: "a1", Text: "one two"}}),
			after:  []RealtimeEvent{done(true), speechStopped("u2")},
			want:   "", finish: "interrupted",
		},
		"it starts while the caller speaks": {
			after: join(started, text("a1", "one two"), []RealtimeEvent{done(true), speechStopped("u2")}),
			want:  "", sent: "truncate a1 0s", finish: "interrupted",
		},
		"the caller hangs up on it": {
			before: replies("a1", "one two three four"),
			stops:  []Interruption{cut("a1", 2, 4)},
			want:   "assistant: one two /", sent: "truncate a1 2s", finish: "hung_up", answer: "one two",
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			var saw []Message
			f := startCall(t, RunnerConfig{Tools: &recordingTools{names: []string{"lookup"}}, TurnStart: []TurnStartHook{{Name: "see", Run: func(_ context.Context, info TurnStartInfo) ([]Message, error) {
				saw = info.History
				return nil, nil
			}}}})
			f.server(says("u1", "hi")...)
			f.server(c.before...)
			if strings.Contains(f.kinds(), string(EventTurnEnd)) {
				t.Errorf("%s: the turn ended while the reply could still be cut", name)
			}
			f.stops = c.stops
			if c.after != nil {
				f.server(speechStarted())
				f.server(c.after...)
				f.server(heardWords("u2", "wait"))
			}
			sent := strings.Join(f.sent, "|")
			res, err := f.hangUp()
			if c.after == nil {
				sent = strings.Join(f.sent, "|")
			}
			if err != nil || sent != c.sent {
				t.Errorf("%s: sent %q, want %q (%v)", name, sent, c.sent, err)
			}
			want := "user: hi " + c.want
			if got := heardTalk(res.Messages); !strings.HasPrefix(got, strings.TrimSpace(want)) || c.after != nil && got != strings.TrimSpace(want)+" user: wait" {
				t.Errorf("%s: recorded %q, want %q", name, got, want)
			}
			if c.after != nil && heardTalk(saw) != heardTalk(res.Messages) {
				t.Errorf("%s: the hook saw %q", name, heardTalk(saw))
			}
			var first *TurnResult
			for _, ev := range f.emitted {
				if ev.Kind == EventTurnEnd && first == nil {
					first = ev.Result
				}
			}
			if first == nil || first.FinishReason != c.finish || first.Text != c.answer || !strings.HasPrefix(heardTalk(first.Messages), strings.TrimSpace(want)) {
				t.Errorf("%s: the turn ended with %+v, want %q %q", name, first, c.finish, c.answer)
			}
			wantCuts := 0
			if c.after != nil {
				wantCuts = len(c.stops)
			}
			if len(res.Interruptions) != wantCuts {
				t.Errorf("%s: interruptions %+v", name, res.Interruptions)
			}
		})
	}
}

// heardTalk is a conversation on one line, with " /" after a cut message.
func heardTalk(msgs []Message) string {
	var out []string
	for _, m := range msgs {
		l := string(m.Role) + ": " + m.Text
		for _, c := range m.ToolCalls {
			l += " [" + c.Name + "]"
		}
		if m.Interrupted {
			l += " /"
		}
		out = append(out, l)
	}
	return strings.Join(out, " ")
}
