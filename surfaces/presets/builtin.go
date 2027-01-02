package presets

import (
	_ "embed"
	"strings"

	"github.com/panyam/chakra/host"
)

// Coding is the name of the built-in preset for a coding agent.
const Coding = "coding"

// codingPrompt was picked by running it, and the lines without which a habit
// is lost, on the habit cases in examples/coding-agent (#695). Run those again
// after changing it.
//
//go:embed coding.md
var codingPrompt string

//go:embed reviewer.md
var reviewerPrompt string

func builtins() []*Preset {
	return []*Preset{
		{
			Name: Coding, Description: "Edits the code and runs its tests",
			Prompt: strings.TrimSpace(codingPrompt),
			// Timings are left out of the comparison, so two test runs that
			// fail the same way count as a repeat (#285).
			Stuck: &host.StuckDetectorConfig{IgnoreTimings: true},
		},
		{
			Name: "reviewer", Description: "Reviews the code and can't edit it",
			Prompt: strings.TrimSpace(reviewerPrompt), ReadOnly: true,
		},
	}
}
