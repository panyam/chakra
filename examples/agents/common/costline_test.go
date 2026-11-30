package common

import (
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
	"github.com/panyam/chakra/eval"
)

func TestTheWalksCostLineNamesTheCustomersShare(t *testing.T) {
	prices := eval.Prices{"agent": connection.Price{Input: 1, Output: 1}, "customer": connection.Price{Input: 2, Output: 2}}
	rep := eval.SuiteReport{Cases: []eval.CaseReport{
		{UserUsage: map[string]agent.Usage{"customer": {InputTokens: 500_000}}},
		{UserUsage: map[string]agent.Usage{"customer": {OutputTokens: 500_000}}},
		{},
	}}
	got := costLine(rep, prices, 5, 7)
	if want := "This step cost $5.00000, $2.00000 of it on the simulated customers, and the walk has spent $7.00000."; got != want {
		t.Errorf("costLine = %q, want %q", got, want)
	}
	if got := costLine(eval.SuiteReport{Cases: []eval.CaseReport{{}}}, prices, 1, 1); strings.Contains(got, "customers") {
		t.Errorf("a step with no customer names one: %q", got)
	}
}
