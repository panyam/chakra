package wordprob

import (
	"context"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// Agent is wordprob as the exercise, the walk and the calibration run it.
func Agent() common.Agent {
	return common.Agent{
		Name:   "wordprob",
		Ladder: common.Static(Ladder),
		Ladders: map[string]func(context.Context) (eval.Ladder, func(), error){
			"math":           common.Static(MathLadder),
			"decompose":      common.Static(DecomposeLadder),
			"math-decompose": common.Static(MathDecomposeLadder),
			"examples":       ExamplesLadder,
			"steer":          SteerLadder,
			"cascade":        CascadeLadder,
		},
		Instructions: Instructions,
		Scripted:     Scripted,
		About: []string{
			"wordprob answers 50 grade-school word problems from GSM8K, each with one number that code checks exactly.",
			"It's the thinking mission's first task (#395). Its ladder adds what chakra already has, one step at a time, and `make calibrate` measures any step at pass@1 and pass@k.",
		},
		StepNotes: map[string]string{
			"bare":                  "The model gives the answer line alone, with no working and no tools.",
			"+ chain of thought":    "The model works the problem step by step, then ends with \"Answer: <number>\".",
			"+ checked steps":       "Under the vote, the model gets a calc tool for arithmetic, and the prompt asks it to compute every number with the tool. Each number the tool returns is a step that code checked.",
			"chain of thought":      "The model works the problem step by step, then ends with \"Answer: <number>\".",
			"+ decompose":           "One call lists up to five smaller questions. Then the model answers them in order, in one conversation, and solves the problem last.",
			"+ worked examples":     "Before each problem, the three solved problems nearest it from GSM8K's train split, each with its worked solution and answer line. An embedder picks them by the question alone.",
			"+ vote":                "Each problem runs five times, through agent.Consensus, with a seed per draw. The number most draws give wins.",
			"+ checked vote":        "The same five draws, with code checking every equation in each. A draft whose arithmetic fails doesn't count, and the number the most checked drafts give wins.",
			"+ beam search":         "agent.Search builds the solution a line at a time. The model proposes three next lines, code checks their arithmetic, the model judges each one, and the two best partial solutions go on to the next level.",
			"+ best-first":          "The same search, but it always extends the best-scoring partial solution, at any depth, and takes an answer only when no open line scores higher.",
			"escalate a split vote": "The worker votes five times. When fewer than four draws agree, the lead answers instead.",
			"+ MCTS":                "Monte Carlo tree search over the same lines, with code checking only the arithmetic. Each round finishes one partial solution with chain of thought, and its value is higher when its answer agrees with the other rollouts, so the search deepens the branches that agree. The answer leads the tally of rollouts.",
		},
	}
}
