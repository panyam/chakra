package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"testing"

	"github.com/panyam/chakra/practice"
)

// A page taller than the picture would look cut off at every look.
func TestTheScreenshotIsAsTallAsThePage(t *testing.T) {
	if _, err := findChrome(); err != nil {
		t.Skip(err)
	}
	height := func(buttons int) int {
		root := &node{ID: "screen", Type: rootType, Props: map[string]any{"title": "Tall"}}
		for i := range buttons {
			root.Children = append(root.Children, &node{ID: fmt.Sprintf("s%d", i), Type: "Section", Props: map[string]any{"title": "Part"}})
		}
		shot, err := chromeShot(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(shot.Data)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Height
	}
	if short, tall := height(2), height(40); tall < 2000 || short > 600 {
		t.Errorf("the pictures are %d and %d high", short, tall)
	}
}

func TestALookOnlyAfterTheAgentChangedTheScreen(t *testing.T) {
	d := settings(t)
	d.requested()
	if err := d.apply(byUser, edit{Op: opSet, ID: "save", Prop: "label", Value: "Go"}); err != nil {
		t.Fatal(err)
	}
	if d.agentChanged() {
		t.Error("the user's own edit counts as the agent's")
	}
	if err := d.apply("agent", edit{Op: opSet, ID: "save", Prop: "label", Value: "Went"}); err != nil {
		t.Fatal(err)
	}
	if !d.agentChanged() {
		t.Error("the agent's edit doesn't count")
	}
	d.requested()
	if d.agentChanged() {
		t.Error("the last turn's edit counts in this one")
	}
}

// With no browser the answer stands, and it says that nobody looked.
func TestWithoutChromeNobodyLooks(t *testing.T) {
	t.Setenv("CHROME", "/no/such/chrome")
	ext, err := lookConfig{take: chromeShot, judge: rowCounter{}}.extension(settings(t), func(practice.Result, error) {})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ext.TurnEndHooks()); n != 1 {
		t.Fatalf("%d hooks", n)
	}
	if _, err := chromeShot(t.Context(), newDoc().snapshot()); err == nil {
		t.Error("no error from a missing Chrome")
	}
}
