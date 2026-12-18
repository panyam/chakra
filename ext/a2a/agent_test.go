package a2a

import (
	"context"
	"strings"
	"testing"
)

func TestTheToolComesFromTheCard(t *testing.T) {
	r := newRemote(t, replyWith("ok"))
	a, err := NewAgent(context.Background(), Config{URL: r.url})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	defs, _ := a.Tools(context.Background())
	if len(defs) != 1 || defs[0].Name != "currency_agent" {
		t.Fatalf("tools = %+v, want one tool named currency_agent", defs)
	}
	for _, want := range []string{"Converts between currencies.", "- convert: Converts an amount"} {
		if !strings.Contains(defs[0].Description, want) {
			t.Errorf("description %q lacks %q", defs[0].Description, want)
		}
	}
	if a.Card().Name != "Currency Agent" {
		t.Errorf("Card().Name = %q", a.Card().Name)
	}
}

func TestNameAndDescriptionReplaceTheCards(t *testing.T) {
	r := newRemote(t, replyWith("ok"))
	a, err := NewAgent(context.Background(), Config{Card: r.card, Name: "fx", Description: "Ask about rates."})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	defs, _ := a.Tools(context.Background())
	if defs[0].Name != "fx" || defs[0].Description != "Ask about rates." {
		t.Fatalf("tool = %q / %q, want fx / Ask about rates.", defs[0].Name, defs[0].Description)
	}
}

func TestNewAgentFailsWithoutACard(t *testing.T) {
	if _, err := NewAgent(context.Background(), Config{}); err == nil || !strings.Contains(err.Error(), "URL or a Card") {
		t.Fatalf("no URL or Card: err = %v", err)
	}
	r := newRemote(t, replyWith("ok"))
	if _, err := NewAgent(context.Background(), Config{URL: r.url + "/nowhere"}); err == nil || !strings.Contains(err.Error(), "fetch AgentCard") {
		t.Fatalf("bad URL: err = %v", err)
	}
}
