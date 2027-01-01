package main

import (
	"fmt"
	"strings"
	"testing"
)

// Every catalog entry has to show up, or a component the agent added would be
// missing from the screen with no error.
func TestThePreviewShowsEveryCatalogComponent(t *testing.T) {
	sample := map[propKind]any{kindText: "sample words", kindBool: true, kindList: []any{"one", "two"}}
	d := newDoc()
	for _, typ := range addable() {
		props := map[string]any{}
		for name, p := range catalog[typ].props {
			props[name] = sample[p.kind]
			if p.kind == kindOneOf {
				props[name] = p.oneOf[0]
			}
		}
		if err := d.apply(byUser, edit{Op: opAdd, ID: strings.ToLower(typ), Type: typ, Parent: "screen", Props: props}); err != nil {
			t.Fatal(err)
		}
	}
	out := renderScreen(d.snapshot())
	for _, typ := range addable() {
		if !strings.Contains(out, fmt.Sprintf(`data-id="%s"`, strings.ToLower(typ))) {
			t.Errorf("no %s in the preview", typ)
		}
	}
	for _, want := range []string{"checked", "<option>two</option>", `class="c button primary"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in the preview", want)
		}
	}
}

func TestThePreviewEscapesText(t *testing.T) {
	const evil = `"><script>alert(1)</script>`
	d := settings(t)
	for _, e := range []edit{
		{Op: opSet, ID: "screen", Prop: "title", Value: evil},
		{Op: opSet, ID: "email", Prop: "placeholder", Value: evil},
		{Op: opSet, ID: "save", Prop: "label", Value: evil},
		{Op: opAdd, ID: "lang", Type: "Select", Parent: "screen", Props: map[string]any{"label": evil, "options": []any{evil}}},
	} {
		if err := d.apply(byUser, e); err != nil {
			t.Fatal(err)
		}
	}
	if out := previewPage(d.snapshot()); strings.Contains(out, "<script") {
		t.Errorf("the preview has a live script tag:\n%s", out)
	}
}
