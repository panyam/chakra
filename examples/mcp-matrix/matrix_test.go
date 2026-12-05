package matrix

import (
	"bytes"
	"context"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func TestEveryCasePassesOnItsScript(t *testing.T) {
	tab, err := Run(context.Background(), Cases(), []Model{Stub}, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range tab.Cases {
		if c := tab.Cells[i][0]; c.Passes != 2 || c.Runs != 2 {
			t.Errorf("%s: %d/%d passed: %s", name, c.Passes, c.Runs, c.Reason)
		}
	}
	if tab.StubFailed() {
		t.Error("StubFailed() = true with every case passing")
	}
}

// A model that answers without calling the tool fails, even if it happens
// to say the code.
func TestAnswerWithoutTheToolFails(t *testing.T) {
	c := toolCallText()
	c.Script = func(code string) []chakratest.StubTurn { return []chakratest.StubTurn{{Text: code}} }
	cell := only(t, c)
	if cell.Passes != 0 || cell.Reason != "never called get_code" {
		t.Errorf("cell = %+v, want a fail that says get_code was never called", cell)
	}
}

func TestWrongCodeFails(t *testing.T) {
	c := toolCallText()
	c.Script = func(string) []chakratest.StubTurn {
		return []chakratest.StubTurn{
			{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_code"}}},
			{Text: "00000000"},
		}
	}
	cell := only(t, c)
	if cell.Passes != 0 || cell.Reason != "answer lacks the code" {
		t.Errorf("cell = %+v, want a fail that says the answer lacks the code", cell)
	}
}

func TestStubFailureMarksTheTable(t *testing.T) {
	c := toolCallText()
	c.Script = func(string) []chakratest.StubTurn { return []chakratest.StubTurn{{Text: "no idea"}} }
	tab, err := Run(context.Background(), []Case{c}, []Model{Stub}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !tab.StubFailed() {
		t.Error("StubFailed() = false with the stub column failing")
	}
}

func TestTableWrite(t *testing.T) {
	tab := Table{
		Cases:  []string{"tool-call/text", "elicitation"},
		Models: []string{"stub", "qwen-local"},
		Cells: [][]Cell{
			{{Passes: 1, Runs: 1}, {Runs: 1, Reason: "never called get_code"}},
			{{Passes: 3, Runs: 3}, {Passes: 2, Runs: 3, Reason: "answer lacks the code"}},
		},
	}
	var b bytes.Buffer
	if err := tab.Write(&b); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"case             stub   qwen-local",
		"tool-call/text   pass   FAIL: never called get_code",
		"elicitation      pass   2/3: answer lacks the code",
		"",
	}, "\n")
	if b.String() != want {
		t.Errorf("table =\n%s\nwant\n%s", b.String(), want)
	}
}

func only(t *testing.T, c Case) Cell {
	t.Helper()
	tab, err := Run(context.Background(), []Case{c}, []Model{Stub}, 1)
	if err != nil {
		t.Fatal(err)
	}
	return tab.Cells[0][0]
}
