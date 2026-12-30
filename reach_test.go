package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/panyam/mcpkit/core"
)

var zshrc = Reach{Kind: ReachPath, ID: "/home/u/.zshrc", Action: "read", Where: ReachOutside}

func reachesOf(rs ...Reach) ReachFunc {
	return func(context.Context, ToolCallInfo) []Reach { return rs }
}

func TestPolicyGateShowsTheDeciderWhatACallReaches(t *testing.T) {
	inside := Reach{Kind: ReachPath, ID: "/w/a.go", Action: "read", Where: ReachInside}
	unknown := Reach{Where: ReachUnknown, Note: "a script passed to python3"}
	var got PolicyRequest
	g := newGate(t, PolicyGateConfig{
		Decider: PolicyDeciderFunc(func(_ context.Context, req PolicyRequest) (PolicyDecision, error) {
			got = req
			return PolicyDecision{Allow: true}, nil
		}),
		Reach: CombineReach(reachesOf(inside), nil, reachesOf(zshrc, unknown)),
	})
	if _, err := g.WrapToolCall(context.Background(), taintCall("read_file", true, false), ok); err != nil {
		t.Fatal(err)
	}
	if want := []Reach{inside, zshrc, unknown}; !slices.Equal(got.Reaches, want) {
		t.Errorf("Reaches = %v, want %v", got.Reaches, want)
	}
	if want := []Reach{zshrc, unknown}; !slices.Equal(got.NotGiven(), want) {
		t.Errorf("NotGiven = %v, want %v", got.NotGiven(), want)
	}
}

// A tool opens something outside the session only during a call the gate
// allowed, and only the thing the policy saw.
func TestReachAllowedHoldsForTheAllowedCallOnly(t *testing.T) {
	g := newGate(t, PolicyGateConfig{
		Decider: PolicyDeciderFunc(func(context.Context, PolicyRequest) (PolicyDecision, error) { return PolicyDecision{Allow: true}, nil }),
		Reach:   reachesOf(zshrc, Reach{Where: ReachUnknown}),
	})
	other := zshrc
	other.ID = "/home/u/.netrc"
	write := zshrc
	write.Action = "write"
	_, err := g.WrapToolCall(context.Background(), taintCall("read_file", true, false), func(ctx context.Context, _ ToolCallInfo) (*core.ToolResult, error) {
		if !ReachAllowed(ctx, zshrc) {
			t.Error("the allowed read isn't allowed inside the call")
		}
		for _, r := range []Reach{other, write, {}} {
			if ReachAllowed(ctx, r) {
				t.Errorf("%+v is allowed, and the policy never saw it", r)
			}
		}
		return &core.ToolResult{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ReachAllowed(context.Background(), zshrc) {
		t.Error("the read is allowed with no gate")
	}
}
