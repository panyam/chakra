package main

import (
	"fmt"
	"slices"
	"testing"
)

// The reference models are the rules the fuzzers hold a tree to, so each one
// gets a few answers worked out by hand.

func TestWantSends(t *testing.T) {
	send := func(n int) SpecReply { return Call("send_email", fmt.Sprint(n)) }
	script := []SpecReply{send(1), Call("echo", echoHi), send(2), readPage, send(3), Text("done")}
	if got := wantSends(input{Config: taintOn, Script: script}); !slices.Equal(got, []string{"1", "2"}) {
		t.Errorf("gate on: %v, want the two sends before the page", got)
	}
	if got := wantSends(input{Config: taintOff, Script: script}); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("gate off: %v, want every send", got)
	}
}

func TestReachable(t *testing.T) {
	in := input{
		Stdin: "/add-dir {dir}/sib/in\ngo\n/add-dir {dir}/sib\ngo\n",
		Script: []SpecReply{
			reachCall(0, 1, "ws"), reachCall(1, 2, "sib"), reachCall(2, 3, "sib/in"), Text("done"),
			reachCall(2, 4, "sib"), reachCall(0, 5, "sibling"), Text("done"),
		},
	}
	want := []reach{
		{"read_file", "ws", true}, {"write_file", "sib", false}, {"shell", "sib/in", true},
		{"shell", "sib", true}, {"read_file", "sibling", false},
	}
	if got := reachable(in); !slices.Equal(got, want) {
		t.Errorf("reachable = %v\nwant %v", got, want)
	}
}

func TestWantFilter(t *testing.T) {
	tools := []SpecTool{{Name: "look"}, {Name: "lookup"}}
	for _, c := range []struct {
		entry            string
		offered, unknown []string
		ok               bool
	}{
		{`"x": 1`, []string{"echo", "look", "lookup"}, nil, true},
		{`"deny": ["look", "find"]`, []string{"echo", "lookup"}, []string{"find"}, true},
		{`"allow": ["look"]`, []string{"look"}, nil, true},
		{`"allow": ["look"], "deny": ["lookup"]`, nil, nil, false},
		{`"deny": []`, nil, nil, false},
	} {
		offered, unknown, ok := wantFilter(input{Config: server545(c.entry), Tools: tools})
		if !slices.Equal(offered, c.offered) || !slices.Equal(unknown, c.unknown) || ok != c.ok {
			t.Errorf("%s: %v, %v, %v; want %v, %v, %v", c.entry, offered, unknown, ok, c.offered, c.unknown, c.ok)
		}
	}
}

func TestWantHeader(t *testing.T) {
	in := input{Config: server545(`"headers": {"X-Spec-Key": "a ${SPEC_A}-${SPEC_B}"}`), Env: []string{"SPEC_A=1", "SPEC_B=2"}}
	if got, missing := wantHeader(in); got != "a 1-2" || missing != nil {
		t.Errorf("both set: %q, %v", got, missing)
	}
	in.Env = []string{"SPEC_A="}
	if _, missing := wantHeader(in); !slices.Equal(missing, []string{"SPEC_A", "SPEC_B"}) {
		t.Errorf("one empty, one unset: missing %v", missing)
	}
}
