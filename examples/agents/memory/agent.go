package memory

import (
	"github.com/panyam/chakra/examples/agents/common"
)

// Agent is memory as the exercise and the walk run it.
func Agent() common.Agent {
	return common.Agent{
		Name:         "memory",
		Ladder:       Ladder,
		Instructions: Instructions,
		Scripted:     Scripted,
		MaxSteps:     6,
		About: []string{
			"memory is a personal assistant that remembers across sessions. Each question comes from LongMemEval, asked after 8 to 14 earlier conversations with the same user.",
			"The earlier conversations hold about 24,000 tokens, and the model's window holds 16,000. So the whole history never fits, and each step adds a way to carry it.",
			"A case passes when the answer is right. Three things trip a model: a fact said once, sessions ago; a sum over facts from two conversations; and a fact the user changed later.",
		},
		StepNotes: map[string]string{
			"no memory":              "The model gets only the question and today's date.",
			"+ transcript":           "The earlier conversations go before each model call, newest first, until the window is full. The older ones are left out.",
			"+ summaries":            "Each conversation that doesn't fit goes in as a summary, which a model call writes once per question.",
			"+ memory store":         "A store holds every message the user sent, each labelled with its date, and the recall tool searches it for a word or phrase.",
			"+ recall at turn start": "Once at turn start, a semantic store finds the user's five messages most like the question and puts them in front of the model.",
			"+ newest wins":          "The recalled messages are listed in date order, and the prompt says a newer message replaces an older one.",
			"+ lessons per user":     "The first time a user asks, a model call per earlier conversation writes lessons about them, one per topic, into a store under the user's namespace. A newer lesson on a topic replaces the older one. The lessons go in front of the model at turn start.",
		},
	}
}
