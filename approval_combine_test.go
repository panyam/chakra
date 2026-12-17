package agent

import (
	"context"
	"testing"

	"github.com/panyam/mcpkit/core"
)

func claims(c CallClass) ClassifyFunc {
	return func(context.Context, ToolCallInfo) (CallClass, bool) { return c, true }
}

func passes(context.Context, ToolCallInfo) (CallClass, bool) { return CallClass{}, false }

func TestCombineClassifiersLeavesAnUnclaimedCallAlone(t *testing.T) {
	c := CombineClassifiers(nil, passes, passes)
	if _, ok := c(context.Background(), shellInfo("ls")); ok {
		t.Fatal("no classifier claimed the call, but the combination did")
	}
}

func TestCombineClassifiersTakesTheStrictestVerdict(t *testing.T) {
	cases := []struct {
		name   string
		fns    []ClassifyFunc
		want   CallClass
		reason string
	}{
		{
			name: "a lone claim passes through",
			fns:  []ClassifyFunc{passes, claims(CallClass{Disposition: DispositionReadOnly, Key: "ls", Reason: "lists"})},
			want: CallClass{Disposition: DispositionReadOnly, Key: "ls", Reason: "lists"},
		},
		{
			name: "a later stricter claim wins, with its own key",
			fns: []ClassifyFunc{
				claims(CallClass{Disposition: DispositionDestructive, Key: "rm", Reason: "deletes"}),
				claims(CallClass{Disposition: DispositionAlwaysAsk, Reason: "tainted"}),
			},
			want: CallClass{Disposition: DispositionAlwaysAsk, Reason: "tainted; deletes"},
		},
		{
			name: "an earlier stricter claim wins",
			fns: []ClassifyFunc{
				claims(CallClass{Disposition: DispositionForbidden, Reason: "deletes the filesystem"}),
				claims(CallClass{Disposition: DispositionReadOnly, Key: "rm"}),
			},
			want: CallClass{Disposition: DispositionForbidden, Reason: "deletes the filesystem"},
		},
		{
			name: "a tie goes to the earlier claim",
			fns: []ClassifyFunc{
				claims(CallClass{Disposition: DispositionDestructive, Key: "first"}),
				claims(CallClass{Disposition: DispositionDestructive, Key: "second"}),
			},
			want: CallClass{Disposition: DispositionDestructive, Key: "first"},
		},
		{
			name: "a claim with no opinion loses to any opinion",
			fns: []ClassifyFunc{
				claims(CallClass{Key: "k", Reason: "named"}),
				claims(CallClass{Disposition: DispositionReadOnly}),
			},
			want: CallClass{Disposition: DispositionReadOnly, Reason: "named"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CombineClassifiers(tc.fns...)(context.Background(), shellInfo("x"))
			if !ok || got != tc.want {
				t.Fatalf("got %+v (claimed %v), want %+v", got, ok, tc.want)
			}
		})
	}
}

func TestCombineClassifiersStopsAtForbidden(t *testing.T) {
	ran := false
	later := func(context.Context, ToolCallInfo) (CallClass, bool) { ran = true; return CallClass{}, false }
	CombineClassifiers(claims(CallClass{Disposition: DispositionForbidden}), later)(context.Background(), shellInfo("x"))
	if ran {
		t.Fatal("a classifier after a forbidden verdict ran")
	}
}

// A shell classifier rules "git status" read-only. A tainted context then asks only
// before the destructive command, even under ModeAlwaysAllow.
func TestCombinedTaintAsksOnlyBeforeWhatTheShellClassifierCallsDestructive(t *testing.T) {
	taint := NewTaint(TaintConfig{})
	read := taint.Track()
	if _, err := read(context.Background(), ToolCallInfo{Call: ToolCall{Name: "fetch_page"}}, func(context.Context, ToolCallInfo) (*core.ToolResult, error) {
		return &core.ToolResult{}, nil
	}); err != nil {
		t.Fatal(err)
	}

	var asked []string
	gate := NewTieredApproval(
		WithDefaultMode(ModeAlwaysAllow),
		WithClassifier(CombineClassifiers(classifyShell, taint.Classify)),
		WithAsk(func(_ context.Context, info ToolCallInfo) (bool, error) {
			asked = append(asked, shellCmd(info))
			return false, nil
		}),
	)
	run := func(context.Context, ToolCallInfo) (*core.ToolResult, error) { return &core.ToolResult{}, nil }
	if _, err := gate.WrapToolCall(context.Background(), shellInfo("git status"), run); err != nil {
		t.Fatalf("git status was refused: %v", err)
	}
	if _, err := gate.WrapToolCall(context.Background(), shellInfo("rm -rf build"), run); err == nil {
		t.Fatal("rm ran without an ask after untrusted output")
	}
	if len(asked) != 1 || asked[0] != "rm -rf build" {
		t.Fatalf("asked about %q, want only rm -rf build", asked)
	}
}
