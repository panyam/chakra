package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/panyam/mcpkit/core"
)

// SearchToolsName is the tool a ToolSearch gives the model.
const SearchToolsName = "search_tools"

// defaultToolSearchLimit is how many tools one search loads when
// ToolSearchConfig.Limit is zero.
const defaultToolSearchLimit = 5

// ToolSearchConfig configures a ToolSearch.
type ToolSearchConfig struct {
	// Tools lists every tool the agent can call. It is required. It may be
	// the MultiSource that also holds the ToolSearch.
	Tools ToolSource

	// Pinned reports whether a tool is offered on every step without a
	// search. Nil pins nothing, so the model starts with search_tools alone.
	Pinned func(core.ToolDef) bool

	// Limit caps how many tools one search loads. Zero means 5.
	Limit int
}

// ToolSearch lets a model work with hundreds of tools without reading them
// all (#638). Say an agent is connected to a helpdesk, a calendar and a CRM,
// with 300 tools between them. Their definitions would go out on every model
// call. With a ToolSearch the model sees the pinned tools and search_tools. It
// searches for "refund an order", and the matching tools are offered from the
// next step until the turn ends.
//
// It has three parts, and a Runner needs all of them:
//
//   - ToolSearch is a ToolSource that lists search_tools. Add it to the
//     MultiSource that holds the other tools.
//   - StepStage narrows what each model call offers. Put it in
//     RunnerConfig.StepStages.
//   - WrapToolCall refuses a call to a tool that isn't loaded. Put it first in
//     RunnerConfig.ToolMiddleware.
//
// It keeps no state. The stage works out what is loaded from the turn's own
// search_tools calls, so one ToolSearch serves any number of Runners, and a
// resumed turn has the same tools loaded as before. It is not a capability
// boundary. Use a FilterSource to keep a tool from an agent.
type ToolSearch struct {
	cfg ToolSearchConfig
}

// NewToolSearch returns a ToolSearch over cfg.Tools.
func NewToolSearch(cfg ToolSearchConfig) (*ToolSearch, error) {
	if cfg.Tools == nil {
		return nil, errors.New("agent: ToolSearchConfig.Tools is required")
	}
	if cfg.Limit < 0 {
		return nil, fmt.Errorf("agent: ToolSearchConfig.Limit is %d, want 0 or more", cfg.Limit)
	}
	cfg.Limit = cmp.Or(cfg.Limit, defaultToolSearchLimit)
	return &ToolSearch{cfg: cfg}, nil
}

type searchToolsInput struct {
	Query string `json:"query" jsonschema_description:"what you want to do, in a few words, such as 'refund an order'"`
}

// Tools lists search_tools.
func (s *ToolSearch) Tools(context.Context) ([]core.ToolDef, error) {
	def, err := funcToolDef[searchToolsInput](SearchToolsName,
		"Find and load more tools. Most of your tools are not listed until you search for them. Search before you say you can't do something. Matching tools are loaded for the rest of this turn, and you can call them on your next step.",
		[]FuncOption{ReadOnly()})
	if err != nil {
		return nil, err
	}
	return []core.ToolDef{def}, nil
}

// Call runs one search and returns the matches as text, one tool per line.
func (s *ToolSearch) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if name != SearchToolsName {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	query, _ := args["query"].(string)
	if strings.TrimSpace(query) == "" {
		return errorToolResult("query is empty: say what you want to do"), nil
	}
	tools, err := s.cfg.Tools.Tools(ctx)
	if err != nil {
		return nil, err
	}
	found := s.match(s.searchable(tools), query)
	var b strings.Builder
	if len(found) == 0 {
		b.WriteString("No tool matches. Try other words for the same thing.")
	} else {
		b.WriteString("Loaded. You can call these now:")
		for _, t := range found {
			fmt.Fprintf(&b, "\n- %s: %s", t.Name, firstLine(t.Description))
		}
	}
	return &core.ToolResult{Content: []core.Content{{Type: "text", Text: b.String()}}}, nil
}

// StepStage returns the request stage that offers the pinned tools, then
// search_tools, then the tools this turn's searches found. Found tools go
// last, in the order they were found, so a search leaves the earlier part of
// the list as it was and a provider's prompt cache still matches it.
func (s *ToolSearch) StepStage() StepStage {
	return StepStage{
		Name:  "agent.tool_search",
		Scope: ScopeRequest,
		Run: func(_ context.Context, info StepInfo, v StepView) (StepView, error) {
			var offered []core.ToolDef
			for _, t := range v.Tools {
				if t.Name == SearchToolsName || s.pinned(t) {
					offered = append(offered, t)
				}
			}
			searchable := s.searchable(v.Tools)
			loaded := map[string]bool{}
			for _, q := range searchQueries(info.Turn) {
				for _, t := range s.match(searchable, q) {
					if !loaded[t.Name] {
						loaded[t.Name] = true
						offered = append(offered, t)
					}
				}
			}
			v.Tools = offered
			return v, nil
		},
	}
}

// WrapToolCall is the ToolMiddleware that refuses a call to a tool the step
// didn't offer. The model may remember such a tool from an earlier turn, or
// make up its name. It hasn't read the tool's arguments in this turn, so the
// refusal tells it to search first. The refusal costs no step
// (DenyToolFree). A pinned tool passes, since something other than the search
// left it out.
func (s *ToolSearch) WrapToolCall(ctx context.Context, info ToolCallInfo, next ToolCallFunc) (*core.ToolResult, error) {
	if !info.NotOffered || info.Call.Name == SearchToolsName {
		return next(ctx, info)
	}
	tools, err := s.cfg.Tools.Tools(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tools {
		if t.Name == info.Call.Name && s.pinned(t) {
			return next(ctx, info)
		}
	}
	return nil, DenyToolFree(fmt.Sprintf("%s isn't loaded. Call %s to load it, then call it", info.Call.Name, SearchToolsName))
}

func (s *ToolSearch) pinned(t core.ToolDef) bool { return s.cfg.Pinned != nil && s.cfg.Pinned(t) }

// searchable is what a search looks through: every tool the model doesn't
// already have.
func (s *ToolSearch) searchable(tools []core.ToolDef) []core.ToolDef {
	var out []core.ToolDef
	for _, t := range tools {
		if t.Name != SearchToolsName && !s.pinned(t) {
			out = append(out, t)
		}
	}
	return out
}

// searchQueries returns the query of each search_tools call in turn, oldest
// first.
func searchQueries(turn []Message) []string {
	var out []string
	for _, m := range turn {
		for _, c := range m.ToolCalls {
			if c.Name != SearchToolsName {
				continue
			}
			var in searchToolsInput
			if c.Args.Bind(&in) == nil && in.Query != "" {
				out = append(out, in.Query)
			}
		}
	}
	return out
}

// BM25's usual constants. A word in a tool's name counts nameWeight times,
// since a name says what the tool does and a description may mention anything.
const (
	toolSearchK1 = 1.2
	toolSearchB  = 0.75
	nameWeight   = 3
)

// match ranks tools for query by BM25 and returns the best few. A tool that
// shares no word with the query is left out. A tool the query gives by its
// full name comes first.
func (s *ToolSearch) match(tools []core.ToolDef, query string) []core.ToolDef {
	terms := searchWords(query)
	slices.Sort(terms)
	terms = slices.Compact(terms)
	given := strings.FieldsFunc(query, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",;'\"`()", r) })

	counts := make([]map[string]float64, len(tools))
	lengths := make([]float64, len(tools))
	holders := map[string]float64{}
	var total float64
	for i, t := range tools {
		counts[i] = map[string]float64{}
		for _, w := range searchWords(t.Name) {
			counts[i][w] += nameWeight
			lengths[i] += nameWeight
		}
		for _, w := range searchWords(t.Title + " " + t.Description) {
			counts[i][w]++
			lengths[i]++
		}
		for w := range counts[i] {
			holders[w]++
		}
		total += lengths[i]
	}

	type hit struct {
		tool  core.ToolDef
		score float64
	}
	var hits []hit
	for i, t := range tools {
		score := 0.0
		for _, w := range terms {
			n := counts[i][w]
			if n == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(tools))-holders[w]+0.5)/(holders[w]+0.5))
			score += idf * n * (toolSearchK1 + 1) / (n + toolSearchK1*(1-toolSearchB+toolSearchB*lengths[i]*float64(len(tools))/total))
		}
		if slices.Contains(given, t.Name) {
			score = math.Inf(1)
		}
		if score > 0 {
			hits = append(hits, hit{t, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	hits = hits[:min(len(hits), s.cfg.Limit)]
	out := make([]core.ToolDef, len(hits))
	for i, h := range hits {
		out[i] = h.tool
	}
	return out
}

// searchStopWords are the words in a request that say nothing about which
// tool it needs.
var searchStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "by": true, "for": true, "from": true, "in": true, "is": true, "it": true,
	"my": true, "of": true, "on": true, "or": true, "the": true, "this": true, "to": true, "tool": true, "with": true,
}

// searchWords splits text into lower-case words, with refundOrder,
// refund_order and "refund orders" all giving refund and order.
func searchWords(text string) []string {
	var out []string
	var word []rune
	flush := func() {
		if len(word) == 0 {
			return
		}
		w := singular(strings.ToLower(string(word)))
		word = word[:0]
		if !searchStopWords[w] {
			out = append(out, w)
		}
	}
	var prev rune
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
		} else {
			if unicode.IsUpper(r) && unicode.IsLower(prev) {
				flush()
			}
			word = append(word, r)
		}
		prev = r
	}
	flush()
	return out
}

// singular drops a plural ending. It is rough, and that is enough, because
// both sides of a match go through it.
func singular(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		return w[:len(w)-1]
	}
	return w
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
