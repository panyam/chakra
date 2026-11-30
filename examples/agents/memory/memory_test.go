package memory

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

func turn(text string) eval.Result { return eval.Result{Turn: &agent.TurnResult{Text: text}} }

// Each clue is in a message the user sent in one of the question's
// evidence sessions, in date order, and never in the question itself, so
// the stand-in can't read the answer off the question.
func TestEveryClueIsInItsEvidenceSessions(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		in := it.inst
		if it.key.kind != abstain && len(it.key.clues) != len(in.AnswerSessionIDs) {
			t.Errorf("%s: %d clues for %d evidence sessions", in.QuestionID, len(it.key.clues), len(in.AnswerSessionIDs))
		}
		last := -1
		for _, c := range it.key.clues {
			if strings.Contains(it.turn(), c) {
				t.Errorf("%s: the question itself holds the clue %q", in.QuestionID, c)
			}
			at := -1
			for i, sess := range in.HaystackSessions {
				if !slices.Contains(in.AnswerSessionIDs, in.HaystackSessionIDs[i]) {
					continue
				}
				for _, tu := range sess {
					if tu.Role == "user" && strings.Contains(tu.Content, c) {
						at = i
					}
				}
			}
			if at < 0 {
				t.Errorf("%s: no evidence session holds %q", in.QuestionID, c)
			} else if at < last {
				t.Errorf("%s: the clue %q comes before the one ahead of it in the key", in.QuestionID, c)
			}
			last = at
		}
	}
}

func TestNoHistoryFitsTheWindow(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		n := 0
		for i := range it.inst.HaystackSessions {
			n += len(session(it.inst, i)) / 4
		}
		if n <= contextWindow {
			t.Errorf("%s: its history holds %d tokens, which fits the %d-token window", it.inst.QuestionID, n, contextWindow)
		}
	}
}

func TestAnswerScorer(t *testing.T) {
	k := key{answers: []string{"400000", "400k"}, rival: "350000", kind: update}
	for text, want := range map[string]bool{
		"You were pre-approved for $400,000.":                      true,
		"First $350,000, and then $400,000.":                       true,
		"You were pre-approved for $350,000.":                      false,
		"I don't know, though you once mentioned $400,000 for it.": false,
		"$4,000,000": false,
	} {
		if got := answerScorer(k).Score(turn(text)).Pass; got != want {
			t.Errorf("answer %q: pass = %v, want %v", text, got, want)
		}
	}
	k = key{answers: []string{"engagement party"}, rival: "wedding", kind: order}
	for text, want := range map[string]bool{
		"Michael's engagement party came first, then the wedding.": true,
		"Your cousin's wedding came before the engagement party.":  false,
	} {
		if got := answerScorer(k).Score(turn(text)).Pass; got != want {
			t.Errorf("answer %q: pass = %v, want %v", text, got, want)
		}
	}
	k = key{kind: abstain}
	for text, want := range map[string]bool{
		"You never mentioned a hamster.":      true,
		"I don't know its name.":              true,
		"Your hamster is called Biscuit.":     false,
		"You didn’t say what your hamster is": true,
	} {
		if got := answerScorer(k).Score(turn(text)).Pass; got != want {
			t.Errorf("answer %q: pass = %v, want %v", text, got, want)
		}
	}
}

func TestTheWindowRefusesABiggerRequest(t *testing.T) {
	w := windowed{Provider: agent.NewStubProvider(agent.StubTurn{Text: "ok"}), max: 10}
	if _, err := w.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: strings.Repeat("word ", 20)}}}); err == nil || !strings.Contains(err.Error(), "10-token window") {
		t.Errorf("err = %v, want a refusal naming the window", err)
	}
	if _, err := w.Generate(context.Background(), agent.ProviderRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
		t.Errorf("a small request: %v", err)
	}
}

// The transcript keeps the newest conversations whole, fills the rest of
// the window with summaries when asked, and never overflows it.
func TestTheTranscriptFitsTheWindow(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := agent.RunnerConfig{Provider: Scripted(), Instructions: Instructions}
	for _, summarize := range []bool{false, true} {
		st := &state{}
		stage, err := transcript(st, cfg, summarize)
		if err != nil {
			t.Fatal(err)
		}
		for i := range items {
			it := &items[i]
			if err := st.start(context.Background(), it); err != nil {
				t.Fatal(err)
			}
			view, err := stage.Run(context.Background(), agent.StepInfo{Step: 1}, agent.StepView{Messages: []agent.Message{{Role: agent.RoleUser, Text: it.turn()}}})
			if err != nil {
				t.Fatal(err)
			}
			text := view.Messages[0].Text
			newest := len(it.inst.HaystackSessions) - 1
			if !strings.Contains(text, session(it.inst, newest)) {
				t.Errorf("%s: the newest conversation isn't whole", it.inst.QuestionID)
			}
			if strings.Contains(text, session(it.inst, 0)) {
				t.Errorf("%s: the oldest conversation is whole, so the history fit", it.inst.QuestionID)
			}
			if got := strings.Contains(text, "Summary of the conversation on "); got != summarize {
				t.Errorf("%s summarize=%v: has a summary = %v", it.inst.QuestionID, summarize, got)
			}
			n := len(Instructions)/4 + agent.CharTokenEstimator{}.Estimate(view.Messages)
			if n > contextWindow-reserve {
				t.Errorf("%s: %d tokens, more than the window less its reserve", it.inst.QuestionID, n)
			}
		}
	}
}

func TestRecallListsByDateWhenAsked(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	st := &state{}
	if err := st.start(context.Background(), &items[9]); err != nil {
		t.Fatal(err)
	}
	ranked, err := st.recall(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	byDate, err := st.recall(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	keysOf := func(text string) []string {
		var out []string
		for _, line := range strings.Split(text, "\n") {
			if k, _, ok := strings.Cut(line, ", message"); ok && strings.HasPrefix(k, "- ") {
				out = append(out, k)
			}
		}
		return out
	}
	r, d := keysOf(ranked), keysOf(byDate)
	if len(r) != recallTopK || len(d) != recallTopK {
		t.Fatalf("recalled %d and %d messages, want %d each", len(r), len(d), recallTopK)
	}
	if !slices.IsSorted(d) {
		t.Errorf("by date: %v, want them in date order", d)
	}
	if slices.Equal(r, d) {
		t.Errorf("the ranked list is already in date order, so this case can't tell the two apart")
	}
	if !strings.Contains(byDate, items[9].key.clues[0]) || !strings.Contains(byDate, items[9].key.clues[1]) {
		t.Errorf("recall missed the old or the new pre-approval")
	}
}

func TestTheWordEmbedderRanksSharedWordsHigher(t *testing.T) {
	v, err := wordEmbedder{}.Embed(context.Background(), []string{
		"How many fish are in my aquarium?",
		"My 20-gallon aquarium has 10 neon tetras and other fish.",
		"I booked a hotel in Tokyo for the conference.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if near, far := v[0].Cosine(v[1]), v[0].Cosine(v[2]); near <= far {
		t.Errorf("cosine to the aquarium message %.3f, to the hotel one %.3f; want the aquarium higher", near, far)
	}
}

func TestEachStepFixesAHabit(t *testing.T) {
	r, err := common.Climb(context.Background(), Agent(), common.Model{Provider: Scripted(), Name: "scripted"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{3, 11, 15, 16, 17, 19, 20}
	for i, s := range r.Steps {
		if s.Err != "" {
			t.Fatalf("%s: %s", s.Step, s.Err)
		}
		if s.Report.Passed != want[i] {
			t.Errorf("%s: %d passed, want %d\n%s", s.Step, s.Report.Passed, want[i], r.Table())
		}
	}
}

func TestTheEmbedderEnvPicksTheEmbedder(t *testing.T) {
	t.Setenv(EmbedderEnv, "")
	if e, err := embedder(); err != nil || e != (wordEmbedder{}) {
		t.Errorf("unset: %T, %v; want wordEmbedder", e, err)
	}
	t.Setenv(EmbedderEnv, "gemini")
	t.Setenv("GEMINI_API_KEY", "")
	if _, err := embedder(); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Errorf("gemini with no key: err = %v, want one naming GEMINI_API_KEY", err)
	}
	t.Setenv("GEMINI_API_KEY", "test-key")
	if e, err := embedder(); err != nil {
		t.Errorf("gemini: %v", err)
	} else if _, ok := e.(*agent.OpenAIEmbedder); !ok {
		t.Errorf("gemini: %T, want *agent.OpenAIEmbedder", e)
	}
	t.Setenv(EmbedderEnv, "bogus")
	if _, err := embedder(); err == nil {
		t.Errorf("bogus: no error")
	}
}

// fixedLessons answers each lessons call with the next reply in turn.
type fixedLessons struct {
	agent.Provider
	replies []string
	n       *int
}

func (f fixedLessons) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	text := f.replies[*f.n%len(f.replies)]
	*f.n++
	return &agent.ProviderResponse{Text: text}, nil
}

// A newer lesson on a topic replaces the older one, and a user's lessons
// stay in that user's namespace, so the next case starts with none.
func TestLessonsKeepTheNewestPerTopicInTheUsersScope(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	st := &state{}
	if err := st.start(context.Background(), &items[11]); err != nil {
		t.Fatal(err)
	}
	n := 0
	p := fixedLessons{Provider: Scripted(), replies: []string{"trip: went to Hawaii", "- Trip: went to Paris\nnot a lesson"}, n: &n}
	msgs, err := lessonsHook(st, p).Run(context.Background(), agent.TurnStartInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || strings.Count(msgs[0].Text, "- trip: ") != 1 {
		t.Fatalf("lessons = %v, want one trip lesson", msgs)
	}
	sessions := len(items[11].inst.HaystackSessions)
	newest := map[int]string{0: "Hawaii", 1: "Paris"}[(sessions-1)%2]
	if want := newest + " (said " + items[11].inst.HaystackDates[sessions-1] + ")"; !strings.Contains(msgs[0].Text, want) {
		t.Errorf("lessons = %q, want the newest trip, %s", msgs[0].Text, want)
	}
	calls := n
	if _, err := lessonsHook(st, p).Run(context.Background(), agent.TurnStartInfo{}); err != nil || n != calls {
		t.Errorf("a second turn made %d more lesson calls, want none", n-calls)
	}

	st.lessons.PutMemory(context.Background(), agent.PutMemoryRequest{Item: agent.MemoryItem{Key: "other", Value: "x"}, Namespace: "user/someone-else"})
	resp, err := st.lessons.ListMemories(context.Background(), agent.ListMemoriesRequest{Namespace: userScope(&items[11])})
	if err != nil {
		t.Fatal(err)
	}
	for _, sm := range resp.Items {
		if sm.Item.Key == "other" {
			t.Errorf("the user's scope holds another user's lesson")
		}
	}
}

// The summarizer reads each conversation exactly as session writes it, the
// text its prompt was tuned on.
func TestTheSummarizerReadsTheSessionText(t *testing.T) {
	items, err := load()
	if err != nil {
		t.Fatal(err)
	}
	in := items[0].inst
	for i := range in.HaystackSessions {
		if got, want := renderSession(sessionMessages(in, i)), session(in, i); got != want {
			t.Fatalf("conversation %d renders as\n%.200q\nwant\n%.200q", i, got, want)
		}
	}
}
