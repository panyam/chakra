package longmemeval

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"

	agent "github.com/panyam/chakra"

	"github.com/panyam/chakra/eval"
)

// The retrieval arm's tool names, for a scorer such as eval.ToolCalled.
const (
	SearchMessagesTool = "search_messages"
	ReadSessionTool    = "read_session"
)

// searchInstructions is the retrieval arm's system prompt. The default one
// names remember, recall and forget, which this arm does not offer.
const searchInstructions = "You have talked with this user before. search_messages searches every message of those earlier conversations by keyword, " +
	"and read_session reads one conversation in full, with its date. Search before answering questions about earlier conversations. " +
	"If you were never told something, say you do not know rather than guessing."

// BM25 parameters, at the values most implementations default to.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// The search tool returns 10 hits unless asked for more, and at most 50.
// snippetRunes caps one hit's text.
const (
	defaultHits  = 10
	maxHits      = 50
	snippetRunes = 300
)

// SearchArm returns a DatasetAdapter.Arm for the retrieval control (#534).
//
// It gives the agent a BM25 keyword search over every message of the
// haystack, and a tool that reads one session in full. It calls no model to
// ingest and keeps no memory beyond the raw messages. A memory system graded
// next to it therefore shows what it adds over plain search. The LongMemEval
// paper measures retrieval arms of this kind.
//
// The arm runs NewSearchMemory through MemoryArm, and sets its own
// instructions, which name its two tools and carry the question's date.
func SearchArm() func(context.Context, Instance) (eval.Setup, error) {
	arm := MemoryArm(NewSearchMemory)
	return func(ctx context.Context, inst Instance) (eval.Setup, error) {
		st, err := arm(ctx, inst)
		st.Instructions = withDate(searchInstructions, inst)
		return st, err
	}
}

// NewSearchMemory builds an empty retrieval memory. Its Ingest indexes each
// message of the session for BM25 and calls no model. Its tools are
// search_messages and read_session. SearchArm uses it with instructions
// that name those tools. A caller that sets its own instructions can pass it
// to MemoryArm directly.
func NewSearchMemory() (SessionMemory, error) {
	m := &searchMemory{byID: map[string]int{}, df: map[string]int{}, tools: agent.NewFuncSource()}
	type searchIn struct {
		Query string `json:"query"`
		Limit int    `json:"limit,omitempty"`
	}
	if err := agent.AddFunc(m.tools, SearchMessagesTool,
		"Searches every message of the earlier conversations for the keywords in query, and returns the best matches with their session id and date. "+
			"limit sets how many messages come back: 10 when unset, at most 50.",
		func(_ context.Context, in searchIn) (string, error) { return m.search(in.Query, in.Limit) },
		agent.ReadOnly()); err != nil {
		return nil, err
	}
	type readIn struct {
		ID string `json:"id"`
	}
	if err := agent.AddFunc(m.tools, ReadSessionTool,
		"Reads one earlier conversation in full, with its date. id is a session id from search_messages.",
		func(_ context.Context, in readIn) (string, error) { return m.read(in.ID) },
		agent.ReadOnly()); err != nil {
		return nil, err
	}
	return m, nil
}

// searchMemory is the retrieval arm's memory: the sessions as given, and a
// BM25 index with one document per message.
type searchMemory struct {
	sessions []Session
	byID     map[string]int
	docs     []searchDoc
	// df counts the documents each term appears in, and totalLen sums the
	// documents' lengths in terms.
	df       map[string]int
	totalLen int
	tools    *agent.FuncSource
}

// searchDoc is one message: where it sits, and its term counts.
type searchDoc struct {
	session, turn int
	tf            map[string]int
	length        int
}

// Ingest indexes the session's messages. It calls no model.
func (m *searchMemory) Ingest(_ context.Context, s Session) (map[string]agent.Usage, error) {
	idx := len(m.sessions)
	m.sessions = append(m.sessions, s)
	m.byID[s.ID] = idx
	for t, turn := range s.Turns {
		terms := tokenize(turn.Content)
		tf := map[string]int{}
		for _, term := range terms {
			tf[term]++
		}
		for term := range tf {
			m.df[term]++
		}
		m.docs = append(m.docs, searchDoc{session: idx, turn: t, tf: tf, length: len(terms)})
		m.totalLen += len(terms)
	}
	return nil, nil
}

// Tools is search_messages and read_session.
func (m *searchMemory) Tools() agent.ToolSource { return m.tools }

// search ranks every message against query by BM25 and renders the top
// limit, best first. Ties keep the dataset's order.
func (m *searchMemory) search(query string, limit int) (string, error) {
	terms := uniq(tokenize(query))
	if len(terms) == 0 {
		return "", fmt.Errorf("the query has no words to search for")
	}
	if limit <= 0 {
		limit = defaultHits
	}
	limit = min(limit, maxHits)

	n := float64(len(m.docs))
	avg := 0.0
	if n > 0 {
		avg = float64(m.totalLen) / n
	}
	type hit struct {
		doc   int
		score float64
	}
	var hits []hit
	for i, d := range m.docs {
		score := 0.0
		for _, term := range terms {
			f := float64(d.tf[term])
			if f == 0 {
				continue
			}
			df := float64(m.df[term])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			score += idf * f * (bm25K1 + 1) / (f + bm25K1*(1-bm25B+bm25B*float64(d.length)/avg))
		}
		if score > 0 {
			hits = append(hits, hit{i, score})
		}
	}
	if len(hits) == 0 {
		return "No messages match " + fmt.Sprintf("%q", query) + ".", nil
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	var b strings.Builder
	for _, h := range hits {
		d := m.docs[h.doc]
		s := m.sessions[d.session]
		turn := s.Turns[d.turn]
		b.WriteString("[" + s.ID)
		if s.Date != "" {
			b.WriteString(" · " + s.Date)
		}
		b.WriteString("] " + turn.Role + ": " + snippet(turn.Content) + "\n")
	}
	return b.String(), nil
}

// read renders one session in full, as memory mode stores it.
func (m *searchMemory) read(id string) (string, error) {
	idx, ok := m.byID[id]
	if !ok {
		return "", fmt.Errorf("no session %q; session ids come from search_messages", id)
	}
	return "Session " + id + "\n" + renderSession(m.sessions[idx]), nil
}

// tokenize lowercases text and splits it on anything that is not a letter or
// a digit.
func tokenize(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func uniq(terms []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range terms {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// snippet cuts text to snippetRunes, on a rune boundary, and marks the cut.
func snippet(text string) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) <= snippetRunes {
		return string(r)
	}
	return string(r[:snippetRunes]) + "…"
}
