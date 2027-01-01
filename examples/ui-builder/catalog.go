package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// propKind is the type of a prop's value.
type propKind string

const (
	kindText  propKind = "text"
	kindBool  propKind = "true or false"
	kindList  propKind = "a list of texts"
	kindOneOf propKind = "one of"
)

// prop is one prop a component takes.
type prop struct {
	kind     propKind
	oneOf    []string
	required bool
}

// component is one entry of the catalog.
type component struct {
	// container components hold children.
	container bool
	props     map[string]prop
}

// rootType is the one component that can't be added, moved or removed.
const rootType = "Screen"

// catalog lists every component a screen may use.
var catalog = map[string]component{
	rootType:  {container: true, props: map[string]prop{"title": {kind: kindText, required: true}}},
	"Section": {container: true, props: map[string]prop{"title": {kind: kindText, required: true}}},
	"Row":     {container: true},
	"Text":    {props: map[string]prop{"text": {kind: kindText, required: true}}},
	"Input": {props: map[string]prop{
		"label":       {kind: kindText, required: true},
		"placeholder": {kind: kindText},
	}},
	"Toggle": {props: map[string]prop{
		"label": {kind: kindText, required: true},
		"on":    {kind: kindBool},
	}},
	"Select": {props: map[string]prop{
		"label":   {kind: kindText, required: true},
		"options": {kind: kindList, required: true},
	}},
	"Button": {props: map[string]prop{
		"label":   {kind: kindText, required: true},
		"variant": {kind: kindOneOf, oneOf: []string{"primary", "secondary", "danger"}},
	}},
}

// checkValue returns v as the kind p wants. Models often send "true" for true
// and "a, b" for a list, so those convert. Anything else is an error the
// model can act on.
func checkValue(typ, name string, v any) (any, error) {
	p, ok := catalog[typ].props[name]
	if !ok {
		return nil, fmt.Errorf("%s has no prop %q. It takes %s", typ, name, propNames(typ))
	}
	bad := fmt.Errorf("%s's %s is %s, and got %v", typ, name, p.describe(), v)
	switch p.kind {
	case kindBool:
		switch v {
		case true, "true":
			return true, nil
		case false, "false":
			return false, nil
		}
		return nil, bad
	case kindList:
		var out []string
		switch v := v.(type) {
		case string:
			for s := range strings.SplitSeq(v, ",") {
				out = append(out, strings.TrimSpace(s))
			}
		case []string:
			out = slices.Clone(v)
		case []any:
			for _, e := range v {
				s, ok := e.(string)
				if !ok {
					return nil, bad
				}
				out = append(out, s)
			}
		}
		if len(out) == 0 || slices.Contains(out, "") {
			return nil, bad
		}
		return out, nil
	}
	s, ok := v.(string)
	if !ok || (p.required && strings.TrimSpace(s) == "") || (p.kind == kindOneOf && !slices.Contains(p.oneOf, s)) {
		return nil, bad
	}
	return s, nil
}

// checkProps checks a new component's props, required ones included.
func checkProps(typ string, in map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		v, err := checkValue(typ, name, in[name])
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	for _, name := range slices.Sorted(maps.Keys(catalog[typ].props)) {
		if _, ok := out[name]; !ok && catalog[typ].props[name].required {
			return nil, fmt.Errorf("%s needs the prop %q", typ, name)
		}
	}
	return out, nil
}

func (p prop) describe() string {
	if p.kind == kindOneOf {
		return "one of " + strings.Join(p.oneOf, ", ")
	}
	return string(p.kind)
}

func propNames(typ string) string {
	names := slices.Sorted(maps.Keys(catalog[typ].props))
	if len(names) == 0 {
		return "no props"
	}
	return strings.Join(names, ", ")
}

// addable lists the types an add may use.
func addable() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(catalog)), func(t string) bool { return t == rootType })
}

// catalogText describes the catalog to the model.
func catalogText() string {
	var b strings.Builder
	for _, typ := range addable() {
		c := catalog[typ]
		b.WriteString("- " + typ)
		if c.container {
			b.WriteString(" (holds other components)")
		}
		for i, name := range slices.Sorted(maps.Keys(c.props)) {
			sep := ", "
			if i == 0 {
				sep = ": "
			}
			p := c.props[name]
			fmt.Fprintf(&b, "%s%s (%s", sep, name, p.describe())
			if p.required {
				b.WriteString(", required")
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	return b.String()
}
