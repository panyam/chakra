package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// runHeld runs a turn whose first reply comes in pieces, and returns the text
// events' text.
func runHeld(t *testing.T, hold ReplyHold, check ReplyCheck, turns ...StubTurn) (*TurnResult, []Event, []string, error) {
	t.Helper()
	cfg := RunnerConfig{Provider: NewStubProvider(turns...), HoldReply: hold}
	if check != nil {
		cfg.ReplyChecks = []ReplyCheck{check}
	}
	res, events, err := runTurnEnd(t, cfg)
	var texts []string
	for _, e := range kindsOf(events, EventTextDelta) {
		texts = append(texts, e.Text)
	}
	return res, events, texts, err
}

func TestHoldReplyShowsWholeSentencesOrTheWholeReply(t *testing.T) {
	pieces := []string{"Let me", " look. It costs 3", ".5 dollars", "! Fine.\n\nBye", " now"}
	for _, c := range []struct {
		hold ReplyHold
		want []string
	}{
		{HoldNone, pieces},
		{HoldSentence, []string{"Let me look. ", "It costs 3.5 dollars! ", "Fine.\n\n", "Bye now"}},
		{HoldAll, []string{strings.Join(pieces, "")}},
	} {
		res, _, texts, err := runHeld(t, c.hold, nil, streamed(pieces...))
		if err != nil || !slices.Equal(texts, c.want) {
			t.Errorf("%q: showed %q %v, want %q", c.hold, texts, err, c.want)
		}
		if res.Text != strings.Join(pieces, "") || res.Messages[0].Text != res.Text {
			t.Errorf("%q: recorded %q", c.hold, res.Text)
		}
	}
}

// Whoever heard the first sentence can't unhear it, so the record keeps it.
// Without a hold, and with a full one, the record keeps nothing.
func TestAStoppedReplyKeepsTheSentencesAlreadyOut(t *testing.T) {
	first := streamed("Let me look. Your refund is BAD. And more.")
	for _, c := range []struct {
		hold  ReplyHold
		first StubTurn
		shown []string
		kept  string
	}{
		{HoldSentence, first, []string{"Let me look. ", "fine"}, "Let me look. "},
		{HoldSentence, streamed("BAD. More."), []string{"fine"}, ""},
		{HoldAll, first, []string{"fine"}, ""},
		{HoldNone, streamed("Let me look. ", "BAD"), []string{"Let me look. ", "fine"}, ""},
	} {
		for _, stop := range []bool{false, true} {
			v, shown := ReplyVerdict{Retry: badNote}, c.shown
			if stop {
				v, shown = ReplyVerdict{Stop: "no"}, c.shown[:len(c.shown)-1]
			}
			res, events, texts, err := runHeld(t, c.hold, noBad(v), c.first, streamed("fine"))
			if stop != errors.Is(err, ErrTurnStopped) || !slices.Equal(texts, shown) {
				t.Errorf("%q stop=%v: showed %q %v, want %q", c.hold, stop, texts, err, shown)
			}
			w := kindsOf(events, EventTextWithdrawn)
			if len(w) != 1 || w[0].Text != c.kept {
				t.Errorf("%q stop=%v: withdrawn %+v, want %q kept", c.hold, stop, w, c.kept)
			}
			var got, want []string
			for _, m := range res.Messages {
				got = append(got, string(m.Role)+":"+m.Text)
			}
			if c.kept != "" {
				want = append(want, "assistant:"+c.kept)
			}
			if !stop {
				want = append(want, "system:"+badNote, "assistant:fine")
			}
			if !slices.Equal(got, want) {
				t.Errorf("%q stop=%v: recorded %q, want %q", c.hold, stop, got, want)
			}
		}
	}
}

func TestAKeptSentenceHasTheIDItWasShownWith(t *testing.T) {
	r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(streamed("Ok. BAD."), streamed("fine")), HoldReply: HoldSentence, ReplyChecks: []ReplyCheck{noBad(ReplyVerdict{Retry: badNote})}})
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	res, err := r.RunTurn(context.Background(), TurnRequest{TurnID: "t", History: []Message{{Role: RoleUser, Text: "hi"}}, Emit: func(e Event) { events = append(events, e) }})
	if err != nil {
		t.Fatal(err)
	}
	if id := res.Messages[0].ID; id == "" || id != kindsOf(events, EventTextDelta)[0].MessageID || id == res.Messages[1].ID {
		t.Errorf("ids %q %q", id, res.Messages[1].ID)
	}
}

// A check hears about every piece, and Ready says when text is about to be
// shown. What it says doesn't depend on how the provider cut the text up.
func TestReadyIsTheTextAboutToBeShown(t *testing.T) {
	for _, c := range []struct {
		hold  ReplyHold
		ready []string
		calls int
	}{
		{HoldNone, []string{"One. Tw", "o. Th", "ree"}, 3},
		{HoldSentence, []string{"One. ", "Two. ", "Three"}, 6},
		{HoldAll, []string{"One. Two. Three"}, 4},
	} {
		var ready []string
		calls := 0
		_, _, texts, err := runHeld(t, c.hold, func(_ context.Context, r PartialReply) (ReplyVerdict, error) {
			calls++
			if r.Ready != "" {
				ready = append(ready, r.Ready)
			}
			if !strings.HasSuffix(r.Text, r.Ready) {
				t.Errorf("%q: text %q doesn't end with %q", c.hold, r.Text, r.Ready)
			}
			return ReplyVerdict{}, nil
		}, streamed("One. Tw", "o. Th", "ree"))
		if err != nil || !slices.Equal(ready, c.ready) || !slices.Equal(texts, c.ready) || calls != c.calls {
			t.Errorf("%q: ready %q, shown %q, %d calls, %v", c.hold, ready, texts, calls, err)
		}
	}
}

// A voice says "Let me look" while the model still writes the call's
// arguments. A full hold waits for the end.
func TestHeldTextComesOutBeforeAToolCallOrThinking(t *testing.T) {
	for _, next := range []Delta{
		{Kind: DeltaToolCallStart, ToolCallID: "c1", ToolName: "x", Text: "{}"},
		{Kind: DeltaReasoning, Text: "hmm"},
	} {
		for _, hold := range []ReplyHold{HoldSentence, HoldAll} {
			var log []string
			emit := func(e Event) { log = append(log, string(e.Kind)+e.Text) }
			r, err := NewRunner(RunnerConfig{Provider: NewStubProvider(), HoldReply: hold})
			if err != nil {
				t.Fatal(err)
			}
			first := Delta{Kind: DeltaText, Text: "Let me look"}
			s := &watchedStream{stubStream{deltas: []Delta{first, next, {Kind: DeltaFinish}}}, func(i int) {
				if out := slices.Contains(log, "text-deltaLet me look"); i == 2 && out != (hold == HoldSentence) {
					t.Errorf("%s, %q: after the next part began, shown is %v", next.Kind, hold, out)
				}
			}}
			if _, _, err := r.consumeStream(context.Background(), s, 1, emit); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(log, "text-deltaLet me look") {
				t.Errorf("%s, %q: never shown: %q", next.Kind, hold, log)
			}
		}
	}
}

// watchedStream calls before with how many pieces were read already.
type watchedStream struct {
	stubStream
	before func(read int)
}

func (s *watchedStream) Recv() (Delta, error) { s.before(s.i); return s.stubStream.Recv() }

func TestUnknownReplyHoldIsRefused(t *testing.T) {
	if _, err := NewRunner(RunnerConfig{Provider: NewStubProvider(), HoldReply: "word"}); err == nil || !strings.Contains(err.Error(), "word") {
		t.Errorf("%v", err)
	}
}

func TestSentenceEnd(t *testing.T) {
	for s, want := range map[string]string{
		"":                       "",
		"no end yet":             "",
		"maybe.":                 "", // the next character decides
		"v3.5 is out":            "",
		"Yes. No":                "Yes. ",
		"Really?! Yes":           "Really?! ",
		`He said "stop." Then`:   `He said "stop." `,
		"**Done.** Next":         "**Done.** ",
		"a heading\nthen":        "a heading\n",
		"end.\n\n  next":         "end.\n\n  ",
		"好的。下一句":                 "好的。",
		"wait… what":             "wait… ",
		"see foo.go (or bar) ok": "",
	} {
		if got := s[:sentenceEnd(s)]; got != want {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
}

// swapText rewrites ready text, old for new.
func swapText(old, new string) ReplyCheck {
	return func(_ context.Context, r PartialReply) (ReplyVerdict, error) {
		if !strings.Contains(r.Ready, old) {
			return ReplyVerdict{}, nil
		}
		s := strings.ReplaceAll(r.Ready, old, new)
		return ReplyVerdict{Rewrite: &s}, nil
	}
}

func TestRewriteChangesWhatIsShownAndRecorded(t *testing.T) {
	for _, c := range []struct {
		name     string
		hold     ReplyHold
		old, new string
		want     []string
	}{
		{"sentence", HoldSentence, "4111-1111", "[card]", []string{"Hi. ", "Card [card]. ", "Bye"}},
		{"longer than it was", HoldSentence, "4111-1111", "[a card number]", []string{"Hi. ", "Card [a card number]. ", "Bye"}},
		{"dropped", HoldSentence, "Card 4111-1111. ", "", []string{"Hi. ", "Bye"}},
		{"whole reply", HoldAll, "4111-1111", "[card]", []string{"Hi. Card [card]. Bye"}},
	} {
		first := streamed("Hi. Card 41", "11-1111. B", "ye")
		first.Deltas = append(first.Deltas, Delta{Kind: DeltaLogprobs, Logprobs: []TokenLogprob{{}}})
		res, _, texts, err := runHeld(t, c.hold, swapText(c.old, c.new), first)
		if err != nil || !slices.Equal(texts, c.want) {
			t.Errorf("%s: showed %q %v, want %q", c.name, texts, err, c.want)
			continue
		}
		if want := strings.Join(c.want, ""); res.Text != want || res.Messages[0].Text != want || res.Logprobs != nil {
			t.Errorf("%s: recorded %q and %q, logprobs %v", c.name, res.Text, res.Messages[0].Text, res.Logprobs)
		}
	}
}

// Each check sees what the one before it made of the text, so a later one can
// still stop it. What was let out stays rewritten.
func TestChecksAfterARewriteSeeTheNewText(t *testing.T) {
	r := RunnerConfig{
		Provider: NewStubProvider(streamed("An apple. A pear. "), streamed("fine")), HoldReply: HoldSentence,
		ReplyChecks: []ReplyCheck{swapText("apple", "plum"), swapText("pear", "BAD"), noBad(ReplyVerdict{Retry: badNote})},
	}
	res, events, err := runTurnEnd(t, r)
	if err != nil || len(res.Messages) != 3 || res.Messages[0].Text != "An plum. " {
		t.Fatalf("%+v %v", res, err)
	}
	if got := shown(events); got != "An plum. fine" {
		t.Errorf("showed %q", got)
	}
}

func TestRewriteFaultsFailTheTurn(t *testing.T) {
	s := "x"
	always := func(v ReplyVerdict) ReplyCheck {
		return func(context.Context, PartialReply) (ReplyVerdict, error) { return v, nil }
	}
	for name, c := range map[string]struct {
		hold ReplyHold
		v    ReplyVerdict
		want string
	}{
		"no hold":       {HoldNone, ReplyVerdict{Rewrite: &s}, "needs RunnerConfig.HoldReply"},
		"nothing ready": {HoldAll, ReplyVerdict{Rewrite: &s}, "no text is ready"},
		"with a retry":  {HoldAll, ReplyVerdict{Rewrite: &s, Retry: "again"}, "rewrites a reply it stops"},
	} {
		if _, _, _, err := runHeld(t, c.hold, always(c.v), streamed("hello")); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTwoRewritesOfOneSentenceAddUp(t *testing.T) {
	r := RunnerConfig{
		Provider: NewStubProvider(streamed("An apple. And more")), HoldReply: HoldSentence,
		ReplyChecks: []ReplyCheck{swapText("apple", "pear"), swapText("pear", "fig"), func(_ context.Context, r PartialReply) (ReplyVerdict, error) {
			if !strings.HasSuffix(r.Text, r.Ready) || strings.Contains(r.Text, "apple") {
				t.Errorf("the last check got %+v", r)
			}
			return ReplyVerdict{}, nil
		}},
	}
	if res, events, err := runTurnEnd(t, r); err != nil || shown(events) != "An fig. And more" || res.Text != shown(events) {
		t.Errorf("showed %q, %+v %v", shown(events), res, err)
	}
}
