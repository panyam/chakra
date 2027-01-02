package helpdesk

// Prompts are the system prompts that #810 compared on the harder tasks. The
// refund procedure adds its own line to each of them.
var Prompts = map[string]string{
	"today":   HardInstructions,
	"minimal": minimalInstructions,
	"habits":  HardInstructions + habits,
}

// minimalInstructions has the shape of τ²-bench's agent prompt: who the agent
// is, and that the policy decides. The app's own facts stay, since a model
// can't guess them.
const minimalInstructions = `You help the support staff at Threadline, an online shop, with their support tickets. Do what the person asks, and always follow the refund policy.

The app asks the person to approve each refund and each email. Nobody answers questions, so finish the job in one go.`

// habits are two habits from the retail prompt in OpenAI's GPT-5 guide, in our
// own words.
const habits = `
- Keep going until every part of the job is done. Before you finish, go through the request again and check each part against what happened.
- After each tool result, think about what it says before you make the next call.`
