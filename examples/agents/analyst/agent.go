package analyst

import (
	"context"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// Agent is analyst as the exercise and the walk run it.
func Agent() common.Agent {
	return common.Agent{
		Name:             "analyst",
		Ladder:           Ladder,
		Ladders:          map[string]func(context.Context) (eval.Ladder, func(), error){"bird": BirdLadder, "bird-hard": BirdHardLadder},
		Instructions:     Instructions,
		Scripted:         Scripted,
		ScriptedFrontier: ScriptedFrontier,
		MaxSteps:         12,
		About: []string{
			"analyst answers questions about Spoke, a year of a small city's bike share, by writing SQL and running it on a SQLite database.",
			"Five tables: stations, bikes, members, trips and repairs. The data is dirty the way real data is. Codes stand for values, some codes are in the wrong case, March and April's trips use another date format, repair issues are typed with stray capitals and spaces, and one station has two ids.",
			"A case passes when the answer's final query returns the same rows as the gold query, in the style of BIRD's execution accuracy, and its report states the answer.",
		},
		StepNotes: map[string]string{
			"run_sql":             "The model gets one tool, run_sql, which runs a read-only query and returns up to 50 rows. It has to find the tables itself.",
			"+ schema":            "The tables' CREATE statements go in the prompt.",
			"+ sample rows":       "Three rows of each table go in the prompt, with every value of the text columns that have few, and the shapes the values of the others take.",
			"+ run check":         "A turn-end hook runs the answer's final query, and refuses an answer with no query, a query that fails, or one that returns nothing.",
			"+ vote":              "Each question runs three times, through agent.Consensus, and the answer whose rows most drafts share wins.",
			"+ frontier on split": "When no two drafts agree, a bigger model answers the question instead. Set it as the second entry of MODELS=, such as MODELS=haiku,sonnet.",
		},
	}
}
