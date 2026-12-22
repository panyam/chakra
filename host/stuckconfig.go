package host

import (
	"fmt"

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
	return agent.NewStuckDetector(agent.StuckConfig{
		Repeats:       c.Repeats,
		Alternations:  c.Alternations,
		Errors:        c.Errors,
		Window:        c.Window,
		WindowRepeats: c.WindowRepeats,
		Policy:        policy,
	})
}
