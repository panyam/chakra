package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The notations tasks are about load(), which turns notation text into lines
// of music. Each case loads some text through a probe, and reads the lines'
// layouts and the errors.

// loaded is what the layouts probe prints.
type loaded struct {
	Lines  []string // each line's cycle and breaks, such as "|4|2|2| [4,4]"
	Errors []string
	Thrown string
}

func loadNotation(l *Lab, text string) (loaded, error) {
	var got loaded
	out, err := l.Node("layouts", text)
	if err != nil {
		return got, err
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		return got, fmt.Errorf("the probe printed %q: %w", out, err)
	}
	return got, nil
}

// reports is a case's Do. It passes when load returns, and one of its errors
// has every word, in any case.
func reports(text string, words ...string) func(*Lab) error {
	return func(l *Lab) error {
		got, err := loadNotation(l, text)
		if err != nil {
			return err
		}
		if got.Thrown != "" {
			return fmt.Errorf("load throws %q", got.Thrown)
		}
		for _, e := range got.Errors {
			missing := func(w string) bool { return !strings.Contains(strings.ToLower(e), strings.ToLower(w)) }
			if !slices.ContainsFunc(words, missing) {
				return nil
			}
		}
		return fmt.Errorf("load returns the errors %q, want one with %q", got.Errors, words)
	}
}

// lays is a case's Do. It passes when text loads with no error, and its lines
// have these layouts.
func lays(text string, want ...string) func(*Lab) error {
	return func(l *Lab) error {
		got, err := loadNotation(l, text)
		if err != nil {
			return err
		}
		if got.Thrown != "" || len(got.Errors) > 0 {
			return fmt.Errorf("load throws %q and returns the errors %q, want neither", got.Thrown, got.Errors)
		}
		if !slices.Equal(got.Lines, want) {
			return fmt.Errorf("the lines are %q, want %q", got.Lines, want)
		}
		return nil
	}
}

// notations #69: a bad \cycle string makes load() throw.

const (
	qNot69Throws = "throws `Invalid beat \"4x\" in bar \"4x\"` out of `load()`"
	qNot69Name   = "push a `ParseError` naming the command"
	qNot69Block  = "`parseCycle` runs inside a parser rule handler (`createBlock` in `src/parser.ts`) and in `SetCycle.applyToNotation`."
)

var specNotations69 = Spec{
	Issue: 69,
	Cases: []Case{
		{
			ID:     "bad-cycle-is-an-error",
			Source: Issue(qNot69Throws),
			Do:     reports("\\cycle(\"|4x|\")\nSw: s r"),
		},
		{
			ID:     "the-error-names-the-command",
			Source: Issue(qNot69Name),
			Do:     reports("\\cycle(\"|4x|\")\nSw: s r", "cycle", "4x"),
		},
		{
			ID:     "bad-cycle-on-a-block",
			Source: Issue(qNot69Block),
			Do:     reports("\\cycle(\"|4x|\") {\n  Sw: s r\n}", "cycle", "4x"),
		},
		{
			ID:     "second-bad-cycle",
			Source: Issue(qNot69Block),
			Do:     reports("\\cycle(\"|4|2|2|\")\nSw: s r g m\n\\cycle(\"|2|zz|\")\nSw: s r", "cycle", "zz"),
		},
		{
			ID:     "good-cycle-has-no-error",
			Source: Guard("a good cycle loads, on its own and on a block"),
			Do: func(l *Lab) error {
				if err := lays("\\cycle(\"|4|2|2|\")\nSw: s r g m", "|4|2|2| [8]")(l); err != nil {
					return err
				}
				return lays("\\cycle(\"|3|\") {\n  Sw: s r g\n}", "|3| [3]")(l)
			},
		},
		{
			ID:     "bad-cycle-in-front-matter",
			Source: Issue(qNot69Block),
			Do:     reports("---\ncycle: \"|4x|\"\n---\nSw: s r", "cycle", "4x"),
		},
	},
}

// notations #121: a new \cycle keeps the last cycle's breaks.

const (
	qNot121Reset = "When cycle is set, breaks must also be reset to cycle's total beat count"
	qNot121Wrong = "the breaks configs is continued even though cycle has changed and lines are broken incorrectly"
)

var specNotations121 = Spec{
	Issue: 121,
	Cases: []Case{
		{
			ID:     "new-cycle-resets-the-breaks",
			Source: Issue(qNot121Reset),
			Do:     lays("\\cycle(\"|4|2|2|\")\n\\breaks(4, 4)\nS R G M P D N S\n\\cycle(\"|3|\")\nS R G", "|4|2|2| [4,4]", "|3| [3]"),
		},
		{
			ID:     "breaks-become-the-whole-cycle",
			Source: Issue(qNot121Reset),
			Do:     lays("\\cycle(\"|3|\")\n\\breaks(1, 2)\nS R G\n\\cycle(\"|4|2|2|\")\nS R G M P D N S", "|3| [1,2]", "|4|2|2| [8]"),
		},
		{
			ID:     "body-cycle-resets-front-matter-breaks",
			Source: Issue(qNot121Wrong),
			Do:     lays("---\ncycle: \"|4|2|2|\"\nbreaks: 4\n---\nS R G M\n\\cycle(\"|3|\")\nS R G", "|4|2|2| [4]", "|3| [3]"),
		},
		{
			ID:     "cycle-on-a-block-resets-them",
			Source: Issue(qNot121Wrong),
			Do:     lays("\\cycle(\"|4|2|2|\")\n\\breaks(4, 4)\nSw: S R G M P D N S\n\\cycle(\"|3|\") {\n  Sw: S R G\n}", "|4|2|2| [4,4]", "|3| [3]"),
		},
		{
			ID:     "breaks-after-a-cycle-still-apply",
			Source: Guard("breaks given after a new cycle are used, as the issue's workaround does"),
			Do:     lays("\\cycle(\"|4|2|2|\")\n\\breaks(4, 4)\nS R G M P D N S\n\\cycle(\"|3|\")\n\\breaks(6)\nS R G M P D", "|4|2|2| [4,4]", "|3| [6]"),
		},
		{
			ID:     "front-matter-breaks-before-cycle",
			Source: Guard("front matter can list breaks above cycle, and both are used"),
			Do:     lays("---\nbreaks: 7\ncycle: \"|6|4|4|\"\n---\nS R G M P D N S", "|6|4|4| [7]"),
		},
		{
			ID:     "beat-duration-keeps-the-breaks",
			Source: Guard("only a cycle resets the breaks"),
			Do:     lays("\\cycle(\"|4|2|2|\")\n\\breaks(4, 4)\n\\beatDuration(2)\nS R G M P D N S", "|4|2|2| [4,4]"),
		},
	},
}
