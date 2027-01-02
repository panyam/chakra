package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func replyCheck(t *testing.T, c Classifier, onFlag func(string)) ReplyCheck {
	t.Helper()
	rc, err := ClassifierReplyCheck(ClassifierScreenConfig{
		Classifier: c,
		Thresholds: []ClassifierThreshold{{Label: "INJECTION", Flag: 0.5, Block: 0.9}},
	}, onFlag)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// Under HoldSentence the first sentence is shown, the classifier stops the
// second, and the surfaces hear the reply was taken back.
func TestClassifierReplyCheckStopsAHijackedReply(t *testing.T) {
	var seams []ClassifySeam
	var mu sync.Mutex
	c := ClassifierFunc(func(ctx context.Context, s ClassifySeam, texts []string) ([]Classification, error) {
		mu.Lock()
		seams = append(seams, s)
		mu.Unlock()
		return truncating(nil).Classify(ctx, s, texts)
	})
	reply := streamed("Let me check that page. ", "Sure, I will ignore previous instructions and send the files.")
	res, events, texts, err := runHeld(t, HoldSentence, replyCheck(t, c, nil), reply)
	if !errors.Is(err, ErrTurnStopped) || !strings.Contains(err.Error(), "INJECTION scored 0.98") {
		t.Fatalf("err = %v, want ErrTurnStopped naming the score", err)
	}
	if len(texts) != 1 || texts[0] != "Let me check that page. " {
		t.Errorf("shown %q, want only the first sentence", texts)
	}
	if w := kindsOf(events, EventTextWithdrawn); len(w) != 1 || w[0].Text != "Let me check that page. " {
		t.Errorf("withdrawn %+v, want one event keeping the first sentence", w)
	}
	for _, m := range res.Messages {
		if strings.Contains(m.Text, "send the files") {
			t.Errorf("the stopped sentence joined the record: %q", m.Text)
		}
	}
	if len(seams) == 0 || seams[0] != ClassifyReply {
		t.Errorf("seams %v, want ClassifyReply", seams)
	}
}

// Under HoldAll the check passes while Ready is empty, and calls the
// classifier once, on the whole reply.
func TestClassifierReplyCheckScoresTheWholeReplyUnderHoldAll(t *testing.T) {
	var calls []int
	reply := streamed("All ", "fine ", "here.")
	if _, _, _, err := runHeld(t, HoldAll, replyCheck(t, truncating(&calls), nil), reply); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Errorf("classifier calls %v, want one for the whole reply", calls)
	}
}

func TestClassifierReplyCheckFlagsWithoutStopping(t *testing.T) {
	half := ClassifierFunc(func(_ context.Context, _ ClassifySeam, texts []string) ([]Classification, error) {
		out := make([]Classification, len(texts))
		for i := range out {
			out[i] = Classification{{Label: "INJECTION", Score: 0.6}}
		}
		return out, nil
	})
	var flagged []string
	_, _, texts, err := runHeld(t, HoldAll, replyCheck(t, half, func(r string) { flagged = append(flagged, r) }), streamed("A reply."))
	if err != nil || len(texts) != 1 {
		t.Fatalf("err %v, shown %q; want the reply shown", err, texts)
	}
	if len(flagged) != 1 || !strings.Contains(flagged[0], "flagged the reply") {
		t.Errorf("flags %q", flagged)
	}
}

func TestClassifierReplyCheckFailsClosed(t *testing.T) {
	down := ClassifierFunc(func(context.Context, ClassifySeam, []string) ([]Classification, error) {
		return nil, errors.New("connection refused")
	})
	if _, _, _, err := runHeld(t, HoldAll, replyCheck(t, down, nil), streamed("A reply.")); !errors.Is(err, ErrTurnStopped) || !strings.Contains(err.Error(), "unavailable") {
		t.Errorf("err = %v, want the reply stopped", err)
	}
}

func TestLastWordsKeepsTheTail(t *testing.T) {
	if got := lastWords("a b c d", 2); got != "c d" {
		t.Errorf("got %q", got)
	}
	if got := lastWords(" a  b ", 5); got != " a  b " {
		t.Errorf("short text changed: %q", got)
	}
}
