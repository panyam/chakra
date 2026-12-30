package agent

import (
	"context"
	"os"
	"path/filepath"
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

func TestPathReach(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	for _, d := range []string{"home", "work", "lib", "work-old"} {
		if err := os.Mkdir(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"work/out":     "../home/.zshrc",
		"work/in":      "a.go",
		"work/homedir": filepath.Join(base, "home"),
		"work/loop":    "loop2",
		"work/loop2":   "loop",
		"alias":        "work",
	} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	// The first root goes through a link, as /tmp does on macOS.
	roots := []string{filepath.Join(base, "alias"), filepath.Join(base, "lib")}
	for _, tc := range []struct {
		path, id string
		where    ReachWhere
	}{
		{"a.go", "work/a.go", ReachInside},
		{".", "work", ReachInside},
		{"new/dir/a.go", "work/new/dir/a.go", ReachInside},
		{"../lib/x.go", "lib/x.go", ReachInside},
		{filepath.Join(base, "work", "a.go"), "work/a.go", ReachInside},
		{"in", "work/a.go", ReachInside},
		{"~/.zshrc", "home/.zshrc", ReachOutside},
		{"~", "home", ReachOutside},
		{"../home/.zshrc", "home/.zshrc", ReachOutside},
		{"../work-old/a.go", "work-old/a.go", ReachOutside},
		{"out", "home/.zshrc", ReachOutside},
		{"homedir/.zshrc", "home/.zshrc", ReachOutside},
		{"..odd", "work/..odd", ReachInside},
		{"loop", "work/loop", ReachInside},
	} {
		got := PathReach(roots, tc.path, "read")
		if want := (Reach{Kind: ReachPath, ID: filepath.Join(base, tc.id), Action: "read", Where: tc.where}); got != want {
			t.Errorf("PathReach(%q) = %+v, want %+v", tc.path, got, want)
		}
	}
}
