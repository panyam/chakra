package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
)

func use(t *testing.T, d *doc, name string, args map[string]any) (text string, isErr bool) {
	t.Helper()
	src, err := docTools(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, given := args["base_version"]; !given && name != readTree {
		_, version := d.read()
		args["base_version"] = version
	}
	res, err := src.Call(context.Background(), name, args)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].Text, res.IsError
}

func TestToolsEditTheTree(t *testing.T) {
	d := settings(t)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{opAdd, map[string]any{"id": "news", "type": "Toggle", "parent": "profile", "after": "name", "props": map[string]any{"label": "News", "on": "true"}}},
		{opMove, map[string]any{"id": "save", "parent": "profile"}},
		{opSet, map[string]any{"id": "email", "prop": "label", "value": "Work email"}},
		{opRemove, map[string]any{"id": "name"}},
	} {
		if text, isErr := use(t, d, tc.name, tc.args); isErr {
			t.Fatalf("%s: %s", tc.name, text)
		}
	}
	text, _ := use(t, d, readTree, nil)
	var read struct {
		Version string
		Screen  node
	}
	if err := json.Unmarshal([]byte(text), &read); err != nil {
		t.Fatal(err)
	}
	got := read.Screen
	if _, version := d.read(); read.Version != version {
		t.Errorf("read_tree gave version %q, and the screen is at %q", read.Version, version)
	}
	if o := outline(&got); o != "screen(profile(news email save) actions)" {
		t.Errorf("got %s", o)
	}
	if n, _ := got.find("email"); n.Props["label"] != "Work email" {
		t.Errorf("email's label is %v", n.Props["label"])
	}
}

// A refused edit has to reach the model as an error it can read, and not as a
// failed dispatch.
func TestTheModelReadsWhyAnEditWasRefused(t *testing.T) {
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"id": "save", "prop": "variant", "value": "purple"}, "one of primary"},
		{map[string]any{"id": 7, "prop": "label", "value": "x"}, "don't fit set_prop"},
	} {
		text, isErr := use(t, settings(t), opSet, tc.args)
		if !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("got %q (error %v), want an error with %q", text, isErr, tc.want)
		}
	}
}

func TestWhatCountsAsTheSameChange(t *testing.T) {
	relabel := edit{Op: opSet, ID: "email", Prop: "label", Value: "Mine"}
	for _, tc := range []struct {
		name string
		user edit
		tool string
		args map[string]any
		held bool
	}{
		{"another prop", relabel, opSet, map[string]any{"id": "email", "prop": "placeholder", "value": "x"}, false},
		{"the same prop", relabel, opSet, map[string]any{"id": "email", "prop": "label", "value": "x"}, true},
		{"a move of a relabelled component", relabel, opMove, map[string]any{"id": "email", "parent": "actions"}, false},
		{"removing what holds it", relabel, opRemove, map[string]any{"id": "profile"}, true},
		{"removing where the user put something", edit{Op: opMove, ID: "save", Parent: "profile"}, opRemove, map[string]any{"id": "profile"}, true},
		{"an edit inside what the user removed", edit{Op: opRemove, ID: "profile"}, opSet, map[string]any{"id": "email", "prop": "label", "value": "x"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := settings(t)
			_, seen := d.read()
			if err := d.apply(byUser, tc.user); err != nil {
				t.Fatal(err)
			}
			src, err := docTools(d)
			if err != nil {
				t.Fatal(err)
			}
			tc.args["base_version"] = seen
			_, err = src.Call(context.Background(), tc.tool, tc.args)
			var held *agent.FreeResultError
			if errors.As(err, &held) != tc.held {
				t.Errorf("held is %v, want %v (%v)", !tc.held, tc.held, err)
			}
		})
	}
}
