package main

import (
	"reflect"
	"strings"
	"testing"
)

// settings is a screen with a section, a button row and an empty section.
func settings(t *testing.T) *doc {
	t.Helper()
	d := newDoc()
	for _, e := range []edit{
		{Op: opAdd, ID: "profile", Type: "Section", Parent: "screen", Props: map[string]any{"title": "Profile"}},
		{Op: opAdd, ID: "email", Type: "Input", Parent: "profile", Props: map[string]any{"label": "Email"}},
		{Op: opAdd, ID: "name", Type: "Input", Parent: "profile", After: front, Props: map[string]any{"label": "Name"}},
		{Op: opAdd, ID: "actions", Type: "Row", Parent: "screen"},
		{Op: opAdd, ID: "save", Type: "Button", Parent: "actions", Props: map[string]any{"label": "Save"}},
	} {
		if err := d.apply(byUser, e); err != nil {
			t.Fatal(e, err)
		}
	}
	return d
}

// outline is the tree's ids, such as screen(profile(name email)).
func outline(n *node) string {
	if len(n.Children) == 0 {
		return n.ID
	}
	var kids []string
	for _, k := range n.Children {
		kids = append(kids, outline(k))
	}
	return n.ID + "(" + strings.Join(kids, " ") + ")"
}

func TestEditsChangeTheTree(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    edit
		want string
	}{
		{"move to another parent", edit{Op: opMove, ID: "save", Parent: "profile", After: "name"}, "screen(profile(name save email) actions)"},
		{"move within a parent", edit{Op: opMove, ID: "name", Parent: "profile", After: "email"}, "screen(profile(email name) actions(save))"},
		{"move to the front", edit{Op: opMove, ID: "actions", Parent: "screen", After: front}, "screen(actions(save) profile(name email))"},
		{"remove with its children", edit{Op: opRemove, ID: "profile"}, "screen(actions(save))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := settings(t)
			if err := d.apply(byUser, tc.e); err != nil {
				t.Fatal(err)
			}
			if got := outline(d.snapshot()); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestARefusedEditSaysWhyAndChangesNothing(t *testing.T) {
	label := map[string]any{"label": "X"}
	for _, tc := range []struct {
		name string
		e    edit
		want string
	}{
		{"unknown component", edit{Op: opAdd, ID: "x", Type: "Carousel", Parent: "screen"}, "no \"Carousel\""},
		{"a second screen", edit{Op: opAdd, ID: "x", Type: rootType, Parent: "screen"}, "no \"Screen\""},
		{"unknown prop", edit{Op: opSet, ID: "save", Prop: "color", Value: "red"}, "no prop \"color\""},
		{"value outside the choices", edit{Op: opSet, ID: "save", Prop: "variant", Value: "purple"}, "one of primary, secondary, danger"},
		{"emptied required prop", edit{Op: opSet, ID: "save", Prop: "label", Value: " "}, "label is text"},
		{"missing required prop", edit{Op: opAdd, ID: "x", Type: "Button", Parent: "actions"}, "needs the prop \"label\""},
		{"id in use", edit{Op: opAdd, ID: "save", Type: "Button", Parent: "actions", Props: label}, "taken"},
		{"id that means the front", edit{Op: opAdd, ID: front, Type: "Button", Parent: "actions", Props: label}, "can't be an id"},
		{"parent that holds nothing", edit{Op: opMove, ID: "save", Parent: "email"}, "holds no other"},
		{"into its own child", edit{Op: opMove, ID: "profile", Parent: "email"}, "into itself"},
		{"after itself", edit{Op: opMove, ID: "email", Parent: "profile", After: "email"}, "after itself"},
		{"after another parent's child", edit{Op: opMove, ID: "save", Parent: "profile", After: "actions"}, "isn't a child"},
		{"removing the screen", edit{Op: opRemove, ID: "screen"}, "can't be moved or removed"},
		{"no such component", edit{Op: opRemove, ID: "ghost"}, "no component"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := settings(t)
			before := d.snapshot()
			err := d.apply(byUser, tc.e)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error with %q", err, tc.want)
			}
			if !reflect.DeepEqual(before, d.snapshot()) {
				t.Error("the tree changed")
			}
		})
	}
}

func TestValuesConvertFromWhatModelsSend(t *testing.T) {
	for _, tc := range []struct {
		typ, prop string
		in, want  any
	}{
		{"Toggle", "on", "true", true},
		{"Toggle", "on", false, false},
		{"Select", "options", "English, French", []string{"English", "French"}},
		{"Select", "options", []any{"English"}, []string{"English"}},
	} {
		got, err := checkValue(tc.typ, tc.prop, tc.in)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s.%s from %v: got %v, %v", tc.typ, tc.prop, tc.in, got, err)
		}
	}
	for _, bad := range []any{"maybe", 3, nil} {
		if _, err := checkValue("Toggle", "on", bad); err == nil {
			t.Errorf("a toggle took %v", bad)
		}
	}
}

func TestAChangeIsNewerThanTheRequestOnlyAfterIt(t *testing.T) {
	d := settings(t)
	_, seen := d.read()
	set := func(text string) {
		if err := d.apply(byUser, edit{Op: opSet, ID: "save", Prop: "label", Value: text}); err != nil {
			t.Fatal(err)
		}
	}
	set("before")
	d.requested()
	set("after")
	_, changes, err := d.ChangesSince(t.Context(), seen)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 || changes[0].AfterRequest || !changes[1].AfterRequest {
		t.Errorf("got %+v", changes)
	}
}
