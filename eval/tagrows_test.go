package eval

import (
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/connection"
)

func TestReportRowsGiveARowPerTag(t *testing.T) {
	cost := func(d float64) *float64 { return &d }
	r := SuiteReport{Cases: []CaseReport{
		{Case: "a", Tags: []string{"hop"}, Pass: true, Cost: cost(0.01), Elapsed: time.Second, Usage: map[string]agent.Usage{"m": {InputTokens: 100, OutputTokens: 10, ReasoningTokens: 4}}},
		{Case: "b", Tags: []string{"hop"}, Pass: false, Cost: cost(0.02), Elapsed: time.Second, Usage: map[string]agent.Usage{"m": {InputTokens: 50}}},
		{Case: "c", Tags: []string{"def"}, Pass: true, Cost: cost(0.03), Elapsed: time.Second},
	}}
	rows := r.TagRows("effort low", "")
	byTag := map[string]connection.Row{}
	for _, x := range rows {
		if x.Connection != "effort low" || x.Runs != 1 {
			t.Errorf("row %+v should name its connection and one run", x)
		}
		byTag[x.Tag] = x
	}
	if all := byTag[""]; all.Pass != 2 || all.Wrong != 1 || all.Dollars == nil || *all.Dollars < 0.0599 || *all.Dollars > 0.0601 || all.Seconds != 3 {
		t.Errorf("the whole-set row = %+v", all)
	}
	if hop := byTag["hop"]; hop.Pass != 1 || hop.Wrong != 1 || hop.TokensIn != 150 || hop.TokensOut != 10 || hop.TokensReasoning != 4 {
		t.Errorf("the hop row = %+v", hop)
	}
	if def := byTag["def"]; def.Pass != 1 || def.Wrong != 0 {
		t.Errorf("the def row = %+v", def)
	}
}

func TestARowWithAnUnpricedCaseHasNoDollars(t *testing.T) {
	cost := 0.01
	r := SuiteReport{Cases: []CaseReport{{Pass: true, Cost: &cost}, {Pass: true}}}
	if d := r.TagRows("x", "")[0].Dollars; d != nil {
		t.Errorf("dollars = %v, want nil since one case had no cost", *d)
	}
}

func TestASuiteCaseCarriesItsTagsToTheReport(t *testing.T) {
	s := Suite{
		Config: agent.RunnerConfig{Provider: chakratest.NewStubProvider(chakratest.StubTurn{Text: "hi"})},
		Cases: []SuiteCase{{
			Scenario: Scenario{Name: "t", Turns: []string{"hello"}},
			Tags:     []string{"hop"},
			Scorers:  func(agent.Provider) []Scorer { return []Scorer{NoError()} },
		}},
	}
	if got := s.Run(t.Context()).Cases[0].Tags; len(got) != 1 || got[0] != "hop" {
		t.Errorf("tags = %v", got)
	}
}
