package main

import (
	"context"
	"io"
	"maps"
	"strings"
	"testing"
)

func TestTheScriptedSession(t *testing.T) {
	requests := session()
	if len(requests) < 10 {
		t.Errorf("the mission asks for at least 10 requests, and there are %d", len(requests))
	}
	var out strings.Builder
	outcomes, _, err := play(t.Context(), scripted{requests: requests}, requests, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range surprises(outcomes, expectedLosses) {
		t.Error(s)
	}
	if t.Failed() {
		t.Log("\n" + out.String())
	}
}

// expected.go only works as a record if a run that loses a change, or stops
// losing one, can't pass.
func TestAnUnexpectedResultIsReported(t *testing.T) {
	requests := session()
	outcomes, _, err := play(context.Background(), scripted{requests: requests}, requests, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fixed := maps.Clone(expectedLosses)
	fixed[4] = "#0"
	delete(fixed, 5)
	got := strings.Join(surprises(outcomes, fixed), "\n")
	for _, want := range []string{"request 4 kept", "request 5 lost"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	requests[0].plan = nil
	outcomes, _, err = play(context.Background(), scripted{requests: requests}, requests, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(surprises(outcomes, expectedLosses), "\n"); !strings.Contains(got, "request 1 isn't done") {
		t.Errorf("a request nobody did wasn't reported: %q", got)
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
			if err := d.apply(tc.user); err != nil {
				t.Fatal(err)
			}
			if tc.then != nil {
				if err := d.apply(*tc.then); err != nil {
					t.Fatal(err)
				}
			}
			if got := kept(d.snapshot(), tc.user); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
