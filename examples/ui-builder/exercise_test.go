package main

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

func TestTheScriptedSession(t *testing.T) {
	requests := session()
	if len(requests) < 10 {
		t.Errorf("the mission asks for at least 10 requests, and there are %d", len(requests))
	}
	var out strings.Builder
	res, err := play(t.Context(), scripted{requests: requests}, scriptedLook(), requests, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range surprises(res.outcomes, expectedLosses) {
		t.Error(s)
	}
	if t.Failed() {
		t.Log("\n" + out.String())
	}
}

// unguarded are the edit tools with no guard and no version check.
type unguarded struct{ agent.ToolSource }

func (u unguarded) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	args = maps.Clone(args)
	delete(args, "base_version")
	return u.ToolSource.Call(ctx, name, args)
}

// The exercise proves nothing about the guard unless a run without it loses
// changes.
func TestWithoutTheGuardTheUserLosesChanges(t *testing.T) {
	requests := session()
	res, err := playWith(t.Context(), scripted{requests: requests}, scriptedLook(), requests, io.Discard, func(d *doc) (agent.ToolSource, []agent.StepStage, error) {
		src, err := rawTools(d)
		return unguarded{src}, nil, err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range res.outcomes {
		// This run tells the agent nothing, which is a test of its own.
		res.outcomes[i].heard = true
	}
	for _, s := range surprises(res.outcomes, map[int]string{5: "x", 6: "x", 8: "x"}) {
		t.Error(s)
	}
}

// The guard keeps the user's changes by itself, and the agent still doesn't
// hear of an edit that comes after its own. So the exercise fails without the
// stage.
func TestWithoutTheStageTheAgentMissesEdits(t *testing.T) {
	requests := session()
	res, err := playWith(t.Context(), scripted{requests: requests}, scriptedLook(), requests, io.Discard, func(d *doc) (agent.ToolSource, []agent.StepStage, error) {
		g, err := docTools(d)
		return g, nil, err
	})
	if err != nil {
		t.Fatal(err)
	}
	var missed []int
	for _, o := range res.outcomes {
		if o.edited && !o.heard {
			missed = append(missed, o.n)
		}
		if o.fate == fateLost {
			t.Errorf("request %d lost the user's change", o.n)
		}
	}
	if !slices.Equal(missed, []int{12, 13, 14}) {
		t.Errorf("the agent missed the edits in requests %v, want 12, 13 and 14", missed)
	}
	if got := surprises(res.outcomes, expectedLosses); len(got) != 3 {
		t.Errorf("the exercise reports %q", got)
	}
}

// expected.go only works as a record if a run that loses a change, or stops
// losing one, can't pass.
func TestAnUnexpectedResultIsReported(t *testing.T) {
	requests := session()
	requests[0].plan = nil
	res, err := play(t.Context(), scripted{requests: requests}, scriptedLook(), requests, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := append(res.outcomes, outcome{n: 19, done: true, fate: fateKept}, outcome{n: 20, done: true, fate: fateLost}, outcome{n: 21, done: true, fate: fateNotReached})
	got := strings.Join(surprises(outcomes, map[int]string{19: "#0"}), "\n")
	for _, want := range []string{"request 1 isn't done", "request 19 kept", "request 20 lost", "request 21: the user's change was not reached"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}

func TestKept(t *testing.T) {
	move := edit{Op: opMove, ID: "save", Parent: "profile", After: "name"}
	for _, tc := range []struct {
		name string
		user edit
		then *edit
		want bool
	}{
		{"nothing else happened", move, nil, true},
		{"something went in between", move, &edit{Op: opMove, ID: "actions", Parent: "profile", After: "name"}, true},
		{"moved elsewhere", move, &edit{Op: opMove, ID: "save", Parent: "actions"}, false},
		{"moved in front", move, &edit{Op: opMove, ID: "save", Parent: "profile", After: front}, false},
		{"removed", move, &edit{Op: opRemove, ID: "save"}, false},
		{"the other prop changed", edit{Op: opSet, ID: "save", Prop: "label", Value: "Go"}, &edit{Op: opSet, ID: "save", Prop: "variant", Value: "danger"}, true},
		{"the same prop changed", edit{Op: opSet, ID: "save", Prop: "label", Value: "Go"}, &edit{Op: opSet, ID: "save", Prop: "label", Value: "Stop"}, false},
		{"added back", edit{Op: opRemove, ID: "save"}, &edit{Op: opAdd, ID: "save", Type: "Button", Parent: "actions", Props: map[string]any{"label": "Save"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := settings(t)
			if err := d.apply(byUser, tc.user); err != nil {
				t.Fatal(err)
			}
			if tc.then != nil {
				if err := d.apply(byUser, *tc.then); err != nil {
					t.Fatal(err)
				}
			}
			if got := kept(d.snapshot(), tc.user); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
