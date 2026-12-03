package research

import (
	"context"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// Agent is research as the exercise and the walk run it.
func Agent() common.Agent {
	return common.Agent{
		Name:         "research",
		Ladder:       Ladder,
		Ladders:      map[string]func(context.Context) (eval.Ladder, func(), error){"effort": EffortLadder, "hard": HardLadder, "offload": OffloadLadder, "offload-hard": OffloadHardLadder},
		Instructions: Instructions,
		Scripted:     Scripted,
		MaxSteps:     12,
		// Every case shares one state: the plan notes, the cost meter and
		// the offload stores. Each case's Setup clears them.
		Serial: true,
		About: []string{
			"research answers questions about Shetland's islands and lighthouses, from snapshots of real pages.",
			"Three sources: Wikipedia pages, Wikivoyage pages, and older revisions of Wikipedia pages, which the archive holds. A search tool and a fetch tool read them, with no network.",
			"A case passes when the answer is right and it cites a page that supports it. Two things trip a model: a question that needs a fact from one page to find another, and an older revision that gives a figure a newer page has replaced.",
		},
		StepNotes: map[string]string{
			"search + fetch":   "The model gets the two tools and a prompt that asks for a short answer and its URLs.",
			"+ citation check": "A turn-end hook refuses an answer that cites nothing, or cites a page the turn never fetched.",
			"+ plan slot":      "The model keeps notes in a slot: the sub-questions, and each fact with its URL. The notes go before every model call.",
			"+ sub-agents":     "search gives way to research, which sends a task to three sub-agents at once, one for each source. Each searches and fetches in its own source and reports facts with URLs.",
			"+ critic":         "A second call to the model reads the cited pages and refuses an answer they don't support.",
			"+ cost cap":       "A token budget across the question and its sub-agents ends a question that runs long.",
			offloadStep:        "fetch returns the whole page, and a page of 4 KB or more becomes its first 400 characters and a ref. The model greps the page with read_tool_result, so later steps resend the stub, not the page.",
			"+ step budget":    "From three steps before the cap, each model call says how many steps are left, and asks the model to answer with what it has.",
		},
	}
}
