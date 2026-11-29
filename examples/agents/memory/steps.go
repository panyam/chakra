package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// The names of the steps' stages, so a later step can take one out.
const (
	transcriptStage = "memory.transcript"
	recallStage     = "memory.recall"
)

// reserve is the room a transcript leaves in the window for the rest of
// the turn: the reply, and any tool calls and results.
const reserve = 1500

// transcript puts the earlier conversations before each model call, newest
// first until the window is full. With summarize, each conversation that
// doesn't fit goes in as a summary, made once per case by a model call
// through the meter. Without it, those conversations are left out.
func transcript(st *state, cfg agent.RunnerConfig, summarize bool) agent.StepStage {
	fixed := len(cfg.Instructions) / 4
	sum := st.meter(cfg.Provider)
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
	}
}

// summarizeInstructions asks for a summary of one earlier conversation.
const summarizeInstructions = `You summarize a conversation between a user and an assistant, for the assistant to read in a later conversation. Keep every fact the user gave about themselves: names, places, numbers, dates, and what they did, bought or plan. Leave out the assistant's advice. Write short notes, and invent nothing.`

// summary is the case's summary of conversation i, made on first use.
func (s *state) summary(ctx context.Context, p agent.Provider, i int) (string, error) {
	s.mu.Lock()
	it, got, ok := s.cur, s.summaries[i], false
	if got != "" {
		ok = true
	}
	s.mu.Unlock()
	if ok {
		return got, nil
	}
	resp, err := p.Generate(ctx, agent.ProviderRequest{
		Instructions: summarizeInstructions,
		Messages:     []agent.Message{{Role: agent.RoleUser, Text: session(it.inst, i)}},
		MaxTokens:    400,
	})
	if err != nil {
		return "", fmt.Errorf("memory: summarizing the conversation on %s: %w", it.inst.HaystackDates[i], err)
	}
	text := "Summary of the conversation on " + it.inst.HaystackDates[i] + ":\n" + strings.TrimSpace(resp.Text) + "\n"
	s.mu.Lock()
	s.summaries[i] = text
	s.mu.Unlock()
	return text, nil
}

// recall puts the user's five messages most like the question before each
// model call, ranked by the semantic store. With byDate it lists them in
// date order instead of by rank, so a newer message comes after the one it
// replaces.
func recall(st *state, byDate bool) agent.StepStage {
	return agent.StepStage{
		Name:  recallStage,
		Scope: agent.ScopeRequest,
		Run: func(ctx context.Context, info agent.StepInfo, view agent.StepView) (agent.StepView, error) {
			text, err := st.recall(ctx, byDate)
			if err != nil || text == "" {
				return view, err
			}
			view.Messages = append([]agent.Message{{Role: agent.RoleSystem, Text: text}}, view.Messages...)
			return view, nil
		},
	}
}

// recallTopK is how many messages recall at turn start brings back.
const recallTopK = 5

func (s *state) recall(ctx context.Context, byDate bool) (string, error) {
	s.mu.Lock()
	it, store, got, emb := s.cur, s.semantic, s.recalled[byDate], s.emb
	s.mu.Unlock()
	if it == nil || got != "" {
		return got, nil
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
	resp, err := store.ListMemories(ctx, agent.ListMemoriesRequest{Query: it.inst.Question, Limit: recallTopK})
	if err != nil {
		return "", err
	}
	items := make([]agent.MemoryItem, len(resp.Items))
	for i, sm := range resp.Items {
		items[i] = sm.Item
	}
	head := "From your memory, the user's messages most like this question:\n"
	if byDate {
		sort.SliceStable(items, func(i, j int) bool { return items[i].Key < items[j].Key })
		head = "From your memory, the user's messages most like this question, oldest first:\n"
	}
	var b strings.Builder
	b.WriteString(head)
	for _, mi := range items {
		fmt.Fprintf(&b, "- %s: %s\n", mi.Key, mi.Value)
	}
	text := b.String()
	s.mu.Lock()
	s.recalled[byDate] = text
	s.mu.Unlock()
	return text, nil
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
