package matrix

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"strings"
	"testing"

	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"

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

// failingProvider fails every call the way the Anthropic SDK reports a bad key.
type failingProvider struct{}

const badKey = `POST "https://api.anthropic.com/v1/messages": 401 Unauthorized (Request-ID: req_1) {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_1"}`

func (failingProvider) Stream(context.Context, agent.ProviderRequest) (agent.Stream, error) {
	return nil, errors.New(badKey)
}

func (failingProvider) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return nil, errors.New(badKey)
}

// A model call that fails says so, rather than blaming the model for never
// calling the tool.
func TestAProviderErrorReadsAsTheError(t *testing.T) {
	tab, err := Run(context.Background(), []Case{toolCallText()}, []Model{{Name: "broken", Provider: failingProvider{}}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := `POST "https://api.anthropic.com/v1/messages": 401 Unauthorized: invalid x-api-key`
	if cell := tab.Cells[0][0]; cell.Passes != 0 || cell.Reason != want {
		t.Errorf("reason = %q, want %q", cell.Reason, want)
	}
}

// The prompt gives the code only for the team the task names, so a call
// without the argument doesn't deliver it, even though the script still
// answers with the code. The cell quotes the call and the server's answer,
// so the reason blames the model's call rather than the host.
func TestPromptWithoutItsArgumentFails(t *testing.T) {
	c := promptGet()
	c.Script = func(code string) []chakratest.StubTurn {
		return []chakratest.StubTurn{
			{ToolCalls: []agent.ToolCall{{ID: "c1", Name: agent.ToolGetPrompt, Args: core.NewRawJSON([]byte(`{"name":"access_code"}`))}}},
			{Text: code},
		}
	}
	want := `no code in the tool result. The model called get_prompt {"name":"access_code"} and got "user: No code for that team."`
	if cell := only(t, c); cell.Passes != 0 || cell.Reason != want {
		t.Errorf("reason = %s\nwant %s", cell.Reason, want)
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

// The answer can hold the code while the host dropped the image, since the
// stub's script answers with the code regardless. The row still fails.
func TestImageRowFailsWhenTheHostSendsNoImage(t *testing.T) {
	c := toolResultImage()
	c.Fixture = func(code string) Fixture {
		srv := server.NewServer(core.ServerInfo{Name: "dropped", Version: "0.1.0"})
		srv.RegisterTool(core.ToolDef{Name: "get_badge", Description: "d", InputSchema: map[string]any{"type": "object"}},
			func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
				return core.ToolResult{Content: []core.Content{{Type: "image", MimeType: "image/png"}}}, nil
			})
		return serve(srv)
	}
	if cell := only(t, c); cell.Passes != 0 || cell.Reason != "the host sent the model no image" {
		t.Errorf("cell = %+v, want a fail that says no image reached the model", cell)
	}
}

// A connection set "images": false gets a note in place of the image. The
// cell says so rather than blaming the model for the wrong code.
func TestImageRowNamesAConnectionWithoutImages(t *testing.T) {
	blind := Model{Name: "blind", Provider: chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_badge"}}},
		chakratest.StubTurn{Text: "I can't see a code"},
	)}
	tab, err := Run(context.Background(), []Case{toolResultImage()}, []Model{blind}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cell := tab.Cells[0][0]; cell.Passes != 0 || cell.Reason != "the connection takes no images" {
		t.Errorf("cell = %+v, want a fail that names the connection", cell)
	}
}

func TestBadgeDrawsEachHexDigit(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(badgePNG("0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w != (16*7-2+6)*10 || h != 130 {
		t.Errorf("badge is %dx%d", w, h)
	}
	for r := range glyphs {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Errorf("unexpected glyph %q", r)
		}
	}
	if len(glyphs) != 16 {
		t.Errorf("%d glyphs, want 16", len(glyphs))
	}
}

func TestEachWireGetsAColumnPerModel(t *testing.T) {
	cols := Columns([]Model{Stub, {Name: "qwen"}}, []string{"stateless", "legacy"})
	var names []string
	for _, c := range cols {
		names = append(names, c.Name+"="+c.wire())
	}
	want := "stub/stateless=stateless stub/legacy=legacy qwen/stateless=stateless qwen/legacy=legacy"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("columns = %s, want %s", got, want)
	}
	if one := Columns([]Model{Stub}, []string{"legacy"}); one[0].Name != "stub" || one[0].wire() != "legacy" {
		t.Errorf("one wire = %+v, want the stub column named stub on legacy", one[0])
	}

	tab, err := Run(context.Background(), []Case{toolCallText()}, Columns([]Model{Stub}, []string{"stateless", "legacy"}), 1)
	if err != nil {
		t.Fatal(err)
	}
	for j, name := range tab.Models {
		if c := tab.Cells[0][j]; c.Passes != 1 {
			t.Errorf("%s: %s", name, c.Reason)
		}
	}
}

func TestAStubFailureOnAnyWireMarksTheTable(t *testing.T) {
	c := toolCallText()
	c.Script = func(string) []chakratest.StubTurn { return []chakratest.StubTurn{{Text: "no idea"}} }
	tab, err := Run(context.Background(), []Case{c}, Columns([]Model{Stub}, []string{"stateless", "legacy"}), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !tab.StubFailed() {
		t.Errorf("StubFailed() = false with columns %v failing", tab.Models)
	}
}
