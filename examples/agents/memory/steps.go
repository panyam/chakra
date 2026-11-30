package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// The names of the steps' stages and hooks, so a later step can take one
// out.
const (
	transcriptStage = "memory.transcript"
	recallHook      = "memory.recall"
)

// reserve is the room a transcript leaves in the window for the rest of
// the turn: the reply, and any tool calls and results.
const reserve = 1500

// transcript puts the earlier conversations before each model call, newest
// first until the window is full. With summarize, each conversation that
// doesn't fit goes in as a summary, made once per case by a model call
// through the meter. Without it, those conversations are left out.
func transcript(st *state, cfg agent.RunnerConfig, summarize bool) (agent.StepStage, error) {
	fixed := len(cfg.Instructions) / 4
	// A conversation can hold more than the window, so the compactor
	// summarizes it a chunk at a time.
	sum, err := agent.NewSummarizingCompactor(agent.SummarizingConfig{
		Provider:     st.meter(cfg.Provider),
		MaxTokens:    contextWindow,
		Instructions: summarizeInstructions,
		ChunkTokens:  contextWindow - reserve,
		ReplyTokens:  400,
		Render:       renderSession,
	})
	if err != nil {
		return agent.StepStage{}, err
	}
	return agent.StepStage{
		Name:  transcriptStage,
		Scope: agent.ScopeRequest,
		Run: func(ctx context.Context, info agent.StepInfo, view agent.StepView) (agent.StepView, error) {
			it := st.current()
			if it == nil {
				return view, nil
			}
			room := contextWindow - reserve - fixed - agent.CharTokenEstimator{}.Estimate(view.Messages) - toolTokens(view.Tools)
			n := len(it.inst.HaystackSessions)
			text := make([]string, n)
			kept := n
			for i := n - 1; i >= 0; i-- {
				s := session(it.inst, i)
				if len(s)/4 > room {
					break
				}
				text[i], room, kept = s, room-len(s)/4, i
			}
			if summarize {
				for i := kept - 1; i >= 0; i-- {
					s, err := st.summary(ctx, sum, i)
					if err != nil {
						return view, err
					}
					if len(s)/4 > room {
						break
					}
					text[i], room = s, room-len(s)/4
				}
			}
			var b strings.Builder
			b.WriteString("Your earlier conversations with this user, oldest first:\n\n")
			for _, t := range text {
				if t != "" {
					b.WriteString(t)
					b.WriteString("\n")
				}
			}
			view.Messages = append([]agent.Message{{Role: agent.RoleSystem, Text: b.String()}}, view.Messages...)
			return view, nil
		},
	}, nil
}

// summarizeInstructions asks for a summary of one earlier conversation.
const summarizeInstructions = `You summarize a conversation between a user and an assistant, for the assistant to read in a later conversation. Keep every fact the user gave about themselves: names, places, numbers, dates, and what they did, bought or plan. Leave out the assistant's advice. Write short notes, and invent nothing.`

// summary is the case's summary of conversation i, made on first use.
func (s *state) summary(ctx context.Context, c *agent.SummarizingCompactor, i int) (string, error) {
	s.mu.Lock()
	it, got, ok := s.cur, s.summaries[i], false
	if got != "" {
		ok = true
	}
	s.mu.Unlock()
	if ok {
		return got, nil
	}
	parts, err := c.Summarize(ctx, sessionMessages(it.inst, i))
	if err != nil {
		return "", fmt.Errorf("memory: summarizing the conversation on %s: %w", it.inst.HaystackDates[i], err)
	}
	text := "Summary of the conversation on " + it.inst.HaystackDates[i] + ":\n" + strings.Join(parts, "\n") + "\n"
	s.mu.Lock()
	s.summaries[i] = text
	s.mu.Unlock()
	return text, nil
}

// recall puts the user's five messages most like the question in front of
// the model, ranked by the semantic store, once at the start of the turn.
// With byDate it lists them in date order instead of by rank, so a newer
// message comes after the one it replaces.
func recall(st *state, byDate bool) agent.TurnStartHook {
	return agent.TurnStartHook{
		Name: recallHook,
		Run: func(ctx context.Context, _ agent.TurnStartInfo) ([]agent.Message, error) {
			text, err := st.recall(ctx, byDate)
			if err != nil || text == "" {
				return nil, err
			}
			return []agent.Message{{Role: agent.RoleSystem, Text: text}}, nil
		},
	}
}

// recallTopK is how many messages recall at turn start brings back.
const recallTopK = 5

func (s *state) recall(ctx context.Context, byDate bool) (string, error) {
	s.mu.Lock()
	it, store, emb := s.cur, s.semantic, s.emb
	s.mu.Unlock()
	if it == nil {
		return "", nil
	}
	if store == nil {
		if emb == nil {
			emb = wordEmbedder{}
		}
		sem, err := agent.NewInMemorySemanticStore(emb)
		if err != nil {
			return "", err
		}
		for _, mi := range messages(it.inst) {
			if _, err := sem.PutMemory(ctx, agent.PutMemoryRequest{Item: mi}); err != nil {
				return "", err
			}
		}
		s.mu.Lock()
		s.semantic, store = sem, sem
		s.mu.Unlock()
	}
	src, err := agent.NewMemorySource(store)
	if err != nil {
		return "", err
	}
	opts := agent.RecallOptions{TopK: recallTopK, Heading: "From your memory, the user's messages most like this question:"}
	if byDate {
		opts.ByDate, opts.Heading = true, "From your memory, the user's messages most like this question, oldest first:"
	}
	return src.RecallRelevant(ctx, it.inst.Question, opts)
}

// lessonsHook puts what the model learned about the user in front of it,
// once at the start of the turn. The lessons live in the user's namespace
// of a store, and a model call writes them from each earlier conversation,
// oldest first, the first time the user asks something. A lesson has a
// topic, and a newer lesson on a topic replaces the older one.
func lessonsHook(st *state, p agent.Provider) agent.TurnStartHook {
	return agent.TurnStartHook{
		Name: "memory.lessons",
		Run: func(ctx context.Context, _ agent.TurnStartInfo) ([]agent.Message, error) {
			src, err := st.learn(ctx, p)
			if err != nil || src == nil {
				return nil, err
			}
			text, err := src.Summary(ctx, agent.SummaryOptions{MaxChars: lessonChars})
			if err != nil || text == "" {
				return nil, err
			}
			return []agent.Message{{Role: agent.RoleSystem, Text: text}}, nil
		},
	}
}

// userScope is the namespace that holds a user's lessons. Each case is a
// different user, so no case reads another's lessons.
func userScope(it *item) string { return "user/" + it.inst.QuestionID }

// lessonChars caps the lessons shown, newest kept, at about 1,000 tokens.
const lessonChars = 4000

// lessonInstructions asks for the lessons in one earlier conversation.
const lessonInstructions = `You read a conversation between a user and an assistant, and note what the assistant should remember about the user. Write one line for each fact the user gave about themselves or something they did, bought or plan, as "topic: fact". The topic is a word or two, such as "car" or "job". Give a fact that changes something the user had said before the same topic as before. Keep names, numbers and dates. Leave out the assistant's advice, and invent nothing.`

// learn writes the current user's lessons on first use, and returns the
// memory source over the user's namespace.
func (s *state) learn(ctx context.Context, p agent.Provider) (*agent.MemorySource, error) {
	s.mu.Lock()
	it, store, done := s.cur, s.lessons, s.learned
	s.mu.Unlock()
	if it == nil {
		return nil, nil
	}
	ns := userScope(it)
	src, err := agent.NewMemorySource(store, agent.WithMemoryNamespaceFunc(func() string { return ns }))
	if err != nil || done {
		return src, err
	}
	for i := range it.inst.HaystackSessions {
		resp, err := p.Generate(ctx, agent.ProviderRequest{
			Instructions: lessonInstructions,
			Messages:     []agent.Message{{Role: agent.RoleUser, Text: session(it.inst, i)}},
			MaxTokens:    400,
		})
		if err != nil {
			return nil, fmt.Errorf("memory: lessons from the conversation on %s: %w", it.inst.HaystackDates[i], err)
		}
		said := saidAt(it.inst.HaystackDates[i], 0)
		for _, line := range strings.Split(resp.Text, "\n") {
			topic, fact, ok := strings.Cut(strings.TrimLeft(strings.TrimSpace(line), "-* "), ":")
			topic, fact = strings.ToLower(strings.TrimSpace(topic)), strings.TrimSpace(fact)
			if !ok || topic == "" || fact == "" {
				continue
			}
			item := agent.MemoryItem{Key: topic, Value: fact + " (said " + it.inst.HaystackDates[i] + ")", CreatedAt: said}
			if _, err := store.PutMemory(ctx, agent.PutMemoryRequest{Item: item, Namespace: ns}); err != nil {
				return nil, err
			}
		}
	}
	s.mu.Lock()
	s.learned = true
	s.mu.Unlock()
	return src, nil
}

// caseTools is the current case's memory tools.
type caseTools struct{ st *state }

func (c caseTools) src() (*agent.MemorySource, error) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	if c.st.plain == nil {
		return nil, fmt.Errorf("memory: no case has started")
	}
	return c.st.plain, nil
}

func (c caseTools) Tools(ctx context.Context) ([]core.ToolDef, error) {
	src, err := c.src()
	if err != nil {
		return nil, err
	}
	return src.Tools(ctx)
}

func (c caseTools) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	src, err := c.src()
	if err != nil {
		return nil, err
	}
	return src.Call(ctx, name, args)
}

func toolTokens(defs []core.ToolDef) int {
	b, _ := json.Marshal(defs)
	return len(b) / 4
}

// windowed refuses a request bigger than the model's window, as a model
// with a small one would.
type windowed struct {
	agent.Provider
	max int
}

func (w windowed) check(req agent.ProviderRequest) error {
	n := (len(req.Instructions))/4 + agent.CharTokenEstimator{}.Estimate(req.Messages) + toolTokens(req.Tools)
	if n > w.max {
		return fmt.Errorf("memory: the request holds about %d tokens, more than the %d-token window", n, w.max)
	}
	return nil
}

func (w windowed) ProviderCapabilities() agent.Capabilities { return agent.CapabilitiesOf(w.Provider) }

func (w windowed) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	if err := w.check(req); err != nil {
		return nil, err
	}
	return w.Provider.Generate(ctx, req)
}

func (w windowed) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	if err := w.check(req); err != nil {
		return nil, err
	}
	return w.Provider.Stream(ctx, req)
}

// wordEmbedder embeds text as its words, hashed into 512 dimensions. Each
// word but a stop word counts 1 + log(count), and the vector has length 1,
// so two texts score high when they share uncommon words. It needs no
// model and no network, so CI and a live run recall the same messages.
// Any agent.Embedder can take its place.
type wordEmbedder struct{}

const embedDims = 512

var wordRE = regexp.MustCompile(`[a-z0-9']+`)

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or but if of to in on at for with by from is are was were be been being i me my we our you your it its this that these those do did does have has had what which who whom how many much when where why can could would should will just so as than then there their they them about into over after before also not no yes am up out`) {
		stopWords[w] = true
	}
}

func (wordEmbedder) Embed(_ context.Context, texts []string) ([]agent.Embedding, error) {
	out := make([]agent.Embedding, len(texts))
	for i, t := range texts {
		counts := map[string]int{}
		for _, w := range wordRE.FindAllString(strings.ToLower(t), -1) {
			if len(w) > 1 && !stopWords[w] {
				counts[w]++
			}
		}
		v := make(agent.Embedding, embedDims)
		for w, n := range counts {
			h := fnv.New32a()
			h.Write([]byte(w))
			v[h.Sum32()%embedDims] += float32(1 + math.Log(float64(n)))
		}
		var sq float64
		for _, x := range v {
			sq += float64(x) * float64(x)
		}
		if sq > 0 {
			l := float32(math.Sqrt(sq))
			for j := range v {
				v[j] /= l
			}
		}
		out[i] = v
	}
	return out, nil
}
