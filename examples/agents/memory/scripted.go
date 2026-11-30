package memory

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Scripted is a stand-in model for CI. It knows each question's key: its
// answer, and the words in each earlier conversation that state it. It
// answers only from what its request shows, and it has three habits, which
// the steps work around:
//
//   - Its summaries keep only the user's sentences that hold a figure, so
//     a sum survives and an event with no number in it is lost.
//   - With a recall tool, it searches once, for one word of the question.
//     A fact in a message without that word stays hidden, until recall at
//     turn start finds the messages most like the whole question.
//   - When it can see both an old fact and the update that replaced it, it
//     answers with whichever it reads first. When its instructions say the
//     newer one holds, it compares their dates.
//   - It needs every event a question names in front of it. Recall brings
//     back five messages, and on a question about two events it can miss
//     one. Its lessons note each event the user tells of, so both are
//     there once the lessons are.
//
// So each step passes more in CI, with no model. Only a live run says what
// a step does for a real one.
func Scripted() agent.Provider { return scripted{} }

type scripted struct{}

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(s.reply(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(s.reply(req)).Generate(ctx, req)
}

var (
	scriptedItems     []item
	scriptedItemsOnce sync.Once
)

func theItems() []item {
	scriptedItemsOnce.Do(func() { scriptedItems, _ = load() })
	return scriptedItems
}

var (
	sentence = regexp.MustCompile(`[^.?!\n]+[.?!]?`)
	digit    = regexp.MustCompile(`[0-9]`)
)

func (scripted) reply(req agent.ProviderRequest) agent.StubTurn {
	if req.Instructions == lessonInstructions && len(req.Messages) == 1 {
		return lessons(req.Messages[0].Text)
	}
	if req.Instructions == summarizeInstructions && len(req.Messages) == 1 {
		var b strings.Builder
		for _, line := range strings.Split(req.Messages[0].Text, "\n") {
			if rest, ok := strings.CutPrefix(line, "user: "); ok {
				for _, sent := range sentence.FindAllString(rest, -1) {
					if digit.MatchString(sent) {
						b.WriteString("- " + strings.TrimSpace(sent) + "\n")
					}
				}
			}
		}
		if b.Len() == 0 {
			b.WriteString("- Nothing to note.\n")
		}
		return agent.StubTurn{Text: b.String()}
	}
	var it *item
	var seen strings.Builder
	recalled := false
	for _, m := range req.Messages {
		seen.WriteString(m.Text)
		seen.WriteString("\n")
		for _, tc := range m.ToolCalls {
			recalled = recalled || tc.Name == agent.RecallToolName
		}
		if m.Role == agent.RoleUser && it == nil {
			for i := range theItems() {
				if strings.Contains(m.Text, theItems()[i].inst.Question) {
					it = &theItems()[i]
				}
			}
		}
	}
	if it == nil {
		return agent.StubTurn{Text: "I don't know."}
	}
	k := it.key
	for _, t := range req.Tools {
		if t.Name == agent.RecallToolName && !recalled {
			b, _ := json.Marshal(map[string]string{"query": k.cue})
			return agent.StubTurn{ToolCalls: []agent.ToolCall{{ID: "recall-1", Name: agent.RecallToolName, Args: core.NewRawJSON(b)}}}
		}
	}
	text := seen.String()
	idk := agent.StubTurn{Text: "I don't know. You haven't told me that."}
	switch k.kind {
	case abstain:
		return idk
	case update:
		oldAt, newAt := strings.Index(text, k.clues[0]), strings.Index(text, k.clues[1])
		switch {
		case newAt < 0 && oldAt < 0:
			return idk
		case newAt < 0:
			return agent.StubTurn{Text: "It's " + k.rival + "."}
		case oldAt < 0:
			return agent.StubTurn{Text: "It's " + k.answers[0] + "."}
		}
		if strings.Contains(req.Instructions, newestRule) || newAt < oldAt {
			return agent.StubTurn{Text: "It's " + k.answers[0] + "."}
		}
		return agent.StubTurn{Text: "It's " + k.rival + "."}
	}
	for _, c := range k.clues {
		if !strings.Contains(text, c) {
			return idk
		}
	}
	return agent.StubTurn{Text: "It's " + k.answers[0] + "."}
}

// event is a sentence that tells of something the user did on a day.
var event = regexp.MustCompile(`\b(today|yesterday)\b`)

// lessons notes each of the user's sentences that tells of an event, under
// a topic of the four words before the day.
func lessons(conversation string) agent.StubTurn {
	var b strings.Builder
	for _, line := range strings.Split(conversation, "\n") {
		rest, ok := strings.CutPrefix(line, "user: ")
		if !ok {
			continue
		}
		for _, sent := range sentence.FindAllString(rest, -1) {
			sent = strings.TrimSpace(sent)
			at := event.FindStringIndex(sent)
			if at == nil {
				continue
			}
			words := strings.Fields(sent[:at[0]])
			topic := strings.Join(words[max(0, len(words)-4):], " ")
			b.WriteString(strings.ReplaceAll(topic, ":", "") + ": " + sent + "\n")
		}
	}
	return agent.StubTurn{Text: b.String()}
}
