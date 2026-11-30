// Package memory is a personal assistant that remembers across sessions
// (#353). Each case is a question from LongMemEval, asked after 8 to 14
// earlier conversations with the same user, about 24,000 tokens in all. The
// model's window holds 16,000, so the whole history never fits. Each step
// adds a way to carry it: a transcript cut to fit, summaries of what
// doesn't fit, a store of the user's messages to search, recall before the
// first model call, a rule that a newer message replaces an older one, and
// lessons a model writes about the user, kept in the user's own namespace.
package memory

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/eval/longmemeval"
	"github.com/panyam/chakra/examples/agents/common"
)

// Instructions is the agent's system prompt on every step.
const Instructions = `You are a personal assistant. You have talked with this user before, in earlier conversations. Answer their question in one short sentence. If nothing you have tells you the answer, say you don't know.`

// contextWindow is the most tokens one model call may hold, as the
// estimator counts them.
const contextWindow = 16000

//go:embed testdata/questions.json
var questionsJSON []byte

// item is one case: the LongMemEval instance and its key.
type item struct {
	inst longmemeval.Instance
	key  key
}

// turn is what the user asks, with the date the app stamps on it.
func (it item) turn() string {
	return "Today is " + it.inst.QuestionDate + ". " + it.inst.Question
}

func load() ([]item, error) {
	var insts []longmemeval.Instance
	if err := json.Unmarshal(questionsJSON, &insts); err != nil {
		return nil, fmt.Errorf("memory: questions.json: %w", err)
	}
	byID := map[string]longmemeval.Instance{}
	for _, in := range insts {
		byID[in.QuestionID] = in
	}
	var out []item
	for _, k := range keys {
		in, ok := byID[k.id]
		if !ok {
			return nil, fmt.Errorf("memory: questions.json has no instance %s", k.id)
		}
		out = append(out, item{inst: in, key: k})
	}
	return out, nil
}

// session renders one earlier conversation as the model reads it.
func session(in longmemeval.Instance, i int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Conversation on %s:\n", in.HaystackDates[i])
	for _, t := range in.HaystackSessions[i] {
		fmt.Fprintf(&b, "%s: %s\n", t.Role, t.Content)
	}
	return b.String()
}

// state is what the current case owns. Cases run one at a time, and each
// case's Setup starts it afresh.
type state struct {
	mu        sync.Mutex
	emb       agent.Embedder
	cur       *item
	m         *common.Meter
	summaries map[int]string
	plain     *agent.MemorySource
	semantic  agent.MemoryStore
	// lessons holds every user's lessons, each in the user's namespace,
	// and learned says the current user's are written.
	lessons agent.MemoryStore
	learned bool
}

// messages is every message the user sent in the earlier conversations,
// one memory item each, keyed and timed by its date.
func messages(in longmemeval.Instance) []agent.MemoryItem {
	var out []agent.MemoryItem
	for i, sess := range in.HaystackSessions {
		n := 0
		for _, t := range sess {
			if t.Role != "user" {
				continue
			}
			n++
			out = append(out, agent.MemoryItem{Key: fmt.Sprintf("%s, message %d", in.HaystackDates[i], n), Value: t.Content, CreatedAt: saidAt(in.HaystackDates[i], n)})
		}
	}
	return out
}

// saidAt is when the nth message of a conversation dated date was said: the
// date, plus n seconds to keep the conversation's messages in order. A date
// that doesn't parse gives the zero time.
func saidAt(date string, n int) time.Time {
	t, err := time.Parse("2006/01/02 (Mon) 15:04", date)
	if err != nil {
		return time.Time{}
	}
	return t.Add(time.Duration(n) * time.Second)
}

// sessionMessages is conversation i as messages, for the summarizer. A
// system message dates it first, and renderSession writes them back as the
// text session gives.
func sessionMessages(in longmemeval.Instance, i int) []agent.Message {
	out := []agent.Message{{Role: agent.RoleSystem, Text: fmt.Sprintf("Conversation on %s:", in.HaystackDates[i])}}
	for _, t := range in.HaystackSessions[i] {
		role := agent.RoleUser
		if t.Role == "assistant" {
			role = agent.RoleAssistant
		}
		out = append(out, agent.Message{Role: role, Text: t.Content})
	}
	return out
}

// renderSession writes messages as session does: the date line, then each
// turn as "role: text". The summaries were tuned on that text, and the
// compactor's own wording lost Haiku two to three questions (#408).
func renderSession(msgs []agent.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Role == agent.RoleSystem {
			b.WriteString(m.Text + "\n")
			continue
		}
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Text)
	}
	return b.String()
}

// start makes the case's memory store. The semantic store waits for its
// first recall, since only the last two steps read it, and an embedder
// may call a model.
func (s *state) start(ctx context.Context, it *item) error {
	plain := agent.NewInMemoryMemoryStore()
	for _, mi := range messages(it.inst) {
		if _, err := plain.PutMemory(ctx, agent.PutMemoryRequest{Item: mi}); err != nil {
			return err
		}
	}
	src, err := agent.NewMemorySource(plain)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cur, s.summaries, s.plain, s.semantic = it, map[int]string{}, src, nil
	s.lessons, s.learned = agent.NewInMemoryMemoryStore(), false
	if s.m != nil {
		s.m.Take()
	}
	return nil
}

func (s *state) current() *item {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// meter returns the ladder's meter, wrapping p the first time.
func (s *state) meter(p agent.Provider) *common.Meter {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = &common.Meter{Provider: p}
	}
	return s.m
}

// spent is what the meter counted for the case, keyed as the suite's model.
func (s *state) spent() map[string]agent.Usage {
	s.mu.Lock()
	m := s.m
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	return map[string]agent.Usage{"": m.Take()}
}

// Ladder returns memory's steps over its questions.
func Ladder(context.Context) (eval.Ladder, func(), error) {
	items, err := load()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	emb, err := embedder()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	st := &state{emb: emb}
	var cs []eval.SuiteCase
	for i := range items {
		it := &items[i]
		cs = append(cs, eval.SuiteCase{
			Scenario: eval.Scenario{Name: it.inst.Question, Turns: []string{it.turn()}},
			Setup: func(ctx context.Context) (eval.Setup, error) {
				return eval.Setup{Spent: st.spent}, st.start(ctx, it)
			},
			Scorers: func(agent.Provider) []eval.Scorer {
				return []eval.Scorer{answerScorer(it.key), eval.NoError()}
			},
		})
	}
	return eval.Ladder{
		Name: "memory",
		Steps: []eval.Step{
			{Name: "no memory", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.Provider = windowed{Provider: cfg.Provider, max: contextWindow}
				return cfg, nil
			}},
			{Name: "+ transcript", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				t, err := transcript(st, cfg, false)
				cfg.StepStages = append(slices.Clip(cfg.StepStages), t)
				return cfg, err
			}},
			{Name: "+ summaries", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				t, err := transcript(st, cfg, true)
				cfg.StepStages = append(without(cfg.StepStages, transcriptStage), t)
				return cfg, err
			}},
			{Name: "+ memory store", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.Tools = caseTools{st}
				cfg.Instructions += "\n" + storeRules
				return cfg, nil
			}},
			{Name: "+ recall at turn start", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				// A turn-start hook's messages reach the model ahead of the
				// transcript stage, which counts them when it fills the window.
				cfg.TurnStart = append(slices.Clip(cfg.TurnStart), recall(st, false))
				return cfg, nil
			}},
			{Name: "+ newest wins", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.TurnStart = slices.DeleteFunc(slices.Clone(cfg.TurnStart), func(h agent.TurnStartHook) bool { return h.Name == recallHook })
				cfg.TurnStart = append(cfg.TurnStart, recall(st, true))
				cfg.Instructions += "\n" + newestRule
				return cfg, nil
			}},
			{Name: "+ lessons per user", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.TurnStart = append(slices.Clip(cfg.TurnStart), lessonsHook(st, st.meter(cfg.Provider)))
				return cfg, nil
			}},
		},
		Cases: cs,
	}, func() {}, nil
}

// EmbedderEnv names the environment variable that picks the semantic
// store's embedder. Unset or "words" embeds with wordEmbedder, with no
// model and no network. "gemini" embeds with Gemini's gemini-embedding-001,
// through OpenAIEmbedder and Gemini's OpenAI-compatible API, and reads
// GEMINI_API_KEY. It makes one request for each message the user sent, so
// a run of the last two steps makes about 2,000.
const EmbedderEnv = "MEMORY_EMBEDDER"

func embedder() (agent.Embedder, error) {
	switch v := os.Getenv(EmbedderEnv); v {
	case "", "words":
		return wordEmbedder{}, nil
	case "gemini":
		key := os.Getenv("GEMINI_API_KEY")
		if key == "" {
			return nil, fmt.Errorf("memory: %s=gemini needs GEMINI_API_KEY", EmbedderEnv)
		}
		return agent.NewOpenAIEmbedder(agent.OpenAIEmbedderConfig{
			BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
			APIKey:  key,
			Model:   "gemini-embedding-001",
		})
	default:
		return nil, fmt.Errorf("memory: %s=%q: want words or gemini", EmbedderEnv, v)
	}
}

const storeRules = `Your memory holds every message the user sent you in earlier conversations, each labelled with its date. Search it with recall, passing a word or a short phrase.`

const newestRule = `The user's messages are in date order. When two of them disagree, the newer one holds: the user changed something.`

// without returns stages without the one called name.
func without(stages []agent.StepStage, name string) []agent.StepStage {
	return slices.DeleteFunc(slices.Clone(stages), func(s agent.StepStage) bool { return s.Name == name })
}

// answerScorer passes an answer that gives one of the key's answers as
// whole words, and an abstention that declines. An answer that says it
// doesn't know fails a question that has an answer, even when it names
// one. For a question that names two choices, the right one has to come
// first.
func answerScorer(k key) eval.Scorer {
	return scorer(func(r eval.Result) eval.Score {
		s := eval.Score{Name: "Answer", Want: strings.Join(k.answers, " or ")}
		if r.Turn == nil {
			s.Detail = "no answer"
			return s
		}
		text := norm(r.Turn.Text)
		if k.kind == abstain {
			s.Want = "a reply that says the user never said"
			s.Pass = declines.MatchString(text)
			if !s.Pass {
				s.Detail = "answered a question the user never gave the facts for"
			}
			return s
		}
		if declines.MatchString(text) {
			s.Detail = "says it doesn't know"
			return s
		}
		at := -1
		for _, a := range k.answers {
			if i := wordIndex(text, norm(a)); i >= 0 && (at < 0 || i < at) {
				at = i
			}
		}
		switch {
		case at < 0:
			s.Detail = "doesn't give the answer"
		case k.kind == order && k.rival != "":
			if r := wordIndex(text, norm(k.rival)); r >= 0 && r < at {
				s.Detail = "names " + k.rival + " first"
				return s
			}
			s.Pass = true
		default:
			s.Pass = true
		}
		if s.Pass {
			s.Value = 1
		}
		return s
	})
}

var declines = regexp.MustCompile(`\b(don't know|do not know|didn't (mention|say|tell)|did not (mention|say|tell)|never (mentioned|said|told)|haven't (mentioned|said|told)|have not (mentioned|said|told)|no (record|information|mention)|not (sure|mentioned)|can't find|cannot find|don't have)\b`)

// norm lowercases text, turns curly apostrophes straight, and drops a
// dollar sign and the commas inside a number, so "$400,000" reads 400000.
func norm(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "’", "'"))
	s = strings.ReplaceAll(s, "$", "")
	return digitComma.ReplaceAllString(s, "$1$2")
}

var digitComma = regexp.MustCompile(`(\d),(\d)`)

// wordIndex is where w first appears in text as whole words, or -1.
func wordIndex(text, w string) int {
	re := regexp.MustCompile(`(^|[^a-z0-9])` + regexp.QuoteMeta(w) + `($|[^a-z0-9])`)
	loc := re.FindStringIndex(text)
	if loc == nil {
		return -1
	}
	return loc[0]
}

type scorer func(eval.Result) eval.Score

func (f scorer) Score(r eval.Result) eval.Score { return f(r) }
