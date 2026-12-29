package host

import (
	"fmt"
	"regexp"

	agent "github.com/panyam/chakra"
)

// StuckDetectorConfig configures the stuck detector that Config.Stuck adds.
// The counts mean what they mean on agent.StuckConfig: zero takes the
// default, and a negative Repeats, Alternations or Errors turns that check
// off. The detector keys each step with agent.DefaultStuckKey, so a step
// repeats when its calls and its tool results match.
type StuckDetectorConfig struct {
	// Repeats is how many steps in a row with the same key trip the
	// detector. Zero means 3.
	Repeats int `json:"repeats,omitempty"`
	// Alternations is how many A B pairs in a row trip it. Zero means 3.
	Alternations int `json:"alternations,omitempty"`
	// Errors is how many failed steps in a row with the same result trip
	// it. Zero means 3.
	Errors int `json:"errors,omitempty"`
	// Window is how many recent steps the window check looks at. Zero
	// leaves the window check off.
	Window int `json:"window,omitempty"`
	// WindowRepeats is how many times the latest step has to come up within
	// Window, counting itself. Zero means 3.
	WindowRepeats int `json:"windowRepeats,omitempty"`
	// Policy says what the detector does about a finding:
	//
	//   - "note", the default, adds a system message that says what repeated.
	//   - "collapse" sends the model one copy of the repeated steps.
	//   - "drop-tools" takes the repeated tools away for the next call.
	//   - "stop" ends the turn with an error.
	//
	// Validate and NewApp refuse any other value.
	Policy string `json:"policy,omitempty"`
	// IgnoreTimings leaves durations such as "0.214s" out of the comparison.
	// Two test runs that fail the same way then count as a repeat, however
	// long each took.
	IgnoreTimings bool `json:"ignoreTimings,omitempty"`
}

// policy maps Policy to its agent.StuckPolicy.
func (c *StuckDetectorConfig) policy() (agent.StuckPolicy, error) {
	switch c.Policy {
	case "", "note":
		return agent.StuckNote(), nil
	case "collapse":
		return agent.CollapseStuckSteps(nil), nil
	case "drop-tools":
		return agent.StuckDropTools(), nil
	case "stop":
		return agent.StuckStop(), nil
	}
	return nil, fmt.Errorf(`stuck.policy %q: use "note", "collapse", "drop-tools" or "stop"`, c.Policy)
}

// stage builds the detector. NewApp has already checked Policy.
func (c *StuckDetectorConfig) stage() agent.StepStage {
	policy, _ := c.policy()
	var key func(agent.StepRecord) (agent.StuckKey, bool)
	if c.IgnoreTimings {
		key = stuckKeyIgnoringTimings
	}
	return agent.NewStuckDetector(agent.StuckConfig{
		Key:           key,
		Repeats:       c.Repeats,
		Alternations:  c.Alternations,
		Errors:        c.Errors,
		Window:        c.Window,
		WindowRepeats: c.WindowRepeats,
		Policy:        policy,
	})
}

// durations matches the timings go test and the exec tools print, such as
// "(0.00s)", "0.214s", "950ms" and "1m2.5s".
var durations = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:h|m(?:\d+(?:\.\d+)?s)?|s|ms|µs|us|ns)\b`)

// stuckKeyIgnoringTimings is agent.DefaultStuckKey over tool results with
// their durations blanked.
func stuckKeyIgnoringTimings(rec agent.StepRecord) (agent.StuckKey, bool) {
	results := make([]agent.Message, len(rec.Results))
	for i, m := range rec.Results {
		m.Text = durations.ReplaceAllString(m.Text, "<t>")
		results[i] = m
	}
	rec.Results = results
	return agent.DefaultStuckKey(rec)
}
