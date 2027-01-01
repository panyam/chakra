package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func call(t *testing.T, d *doc, name string, args map[string]any) (text string, isErr bool) {
	t.Helper()
	src, err := docTools(d)
	if err != nil {
		t.Fatal(err)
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
		if text, isErr := call(t, d, tc.name, tc.args); isErr {
			t.Fatalf("%s: %s", tc.name, text)
		}
	}
	text, _ := call(t, d, readTree, nil)
	var got node
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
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
		text, isErr := call(t, settings(t), opSet, tc.args)
		if !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("got %q (error %v), want an error with %q", text, isErr, tc.want)
		}
	}
}
