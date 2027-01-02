package practice

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/panyam/mcpkit/core"
)

// TurnEnd is the only value Spec.When takes today. The check runs when the
// model answers without calling a tool.
const TurnEnd = "turn_end"

// Spec is one practice as configuration. It gives a check's kind and never
// holds code.
//
//	{"name": "tests-pass-before-done", "kind": "command_passes",
//	 "when": "turn_end", "with": {"command": "test"},
//	 "onFail": "continue", "prompt": "Run the tests before you finish."}
type Spec struct {
	// Name identifies the practice. It must be unique in a list.
	Name string `json:"name"`
	// Kind picks the check from the registered ones.
	Kind string `json:"kind"`
	// When is the hook point. Empty means TurnEnd.
	When string `json:"when,omitempty"`
	// With holds the check's own settings, and each kind defines them.
	With core.RawJSON `json:"with,omitzero"`
	// OnFail, MaxRefusals and Prompt are the fields of Practice.
	OnFail      OnFail `json:"onFail,omitempty"`
	MaxRefusals int    `json:"maxRefusals,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	// Off leaves the practice out, and only Name is then needed. It is for a
	// list that overrides another one by name.
	Off bool `json:"off,omitempty"`
}

// Factory makes a check from a Spec's With. It should refuse a setting it
// doesn't know, as DecodeWith does, so a typo stops startup.
type Factory func(with core.RawJSON) (Check, error)

// Kinds maps each kind to its Factory. A program registers its own checks by
// adding to the map.
type Kinds map[string]Factory

// Build makes the practices specs describes, in order, without those that are
// Off. An unknown kind, a
// repeated name or a bad setting is an error that names the practice.
func (k Kinds) Build(specs []Spec) ([]Practice, error) {
	var out []Practice
	seen := map[string]bool{}
	for i, s := range specs {
		if s.Name == "" {
			return nil, fmt.Errorf("practices[%d]: name is required", i)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("practice %q is listed twice", s.Name)
		}
		seen[s.Name] = true
		if s.Off {
			continue
		}
		if s.When != "" && s.When != TurnEnd {
			return nil, fmt.Errorf("practice %q: when %q: the only hook point is %q", s.Name, s.When, TurnEnd)
		}
		factory, ok := k[s.Kind]
		if !ok {
			return nil, fmt.Errorf("practice %q: kind %q: use one of %s", s.Name, s.Kind, k.names())
		}
		check, err := factory(s.With)
		if err != nil {
			return nil, fmt.Errorf("practice %q: %w", s.Name, err)
		}
		p := Practice{Name: s.Name, Check: check, OnFail: s.OnFail, MaxRefusals: s.MaxRefusals, Prompt: s.Prompt}
		if err := p.Validate(); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (k Kinds) names() string {
	var names []string
	for n := range k {
		names = append(names, fmt.Sprintf("%q", n))
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// DecodeWith decodes a Spec's With into v and refuses fields that v doesn't
// have. An absent With leaves v as it is.
func DecodeWith(with core.RawJSON, v any) error {
	if with.Len() == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(with.Raw()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("with: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("with: more than one JSON value")
	}
	return nil
}
