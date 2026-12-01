package wordprob

import (
	"context"

	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// Agent is wordprob as the exercise, the walk and the calibration run it.
func Agent() common.Agent {
	return common.Agent{
		Name:         "wordprob",
		Ladder:       common.Static(Ladder),
		Ladders:      map[string]func(context.Context) (eval.Ladder, func(), error){"math": common.Static(MathLadder)},
		Instructions: Instructions,
		Scripted:     Scripted,
		About: []string{
			"wordprob answers 50 grade-school word problems from GSM8K, each with one number that code checks exactly.",
			"It's the thinking mission's first task (#395). Its first step is the bare model, which `make calibrate` measures at pass@1 and pass@k.",
		},
		StepNotes: map[string]string{
			"bare": "The model answers from its head, with no tools, and ends with \"Answer: <number>\".",
		},
	}
}
