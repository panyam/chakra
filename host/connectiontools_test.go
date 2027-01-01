package host

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// penTools offers pen to the local connection and brush to the cloud one.
type penTools struct {
	BaseExtension
	conns  map[string]ConnectionConfig
	active func() string
	err    error
	tools  []string
}

func (e *penTools) Name() string { return "art" }

func (e *penTools) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	for _, n := range e.tools {
		err := src.AddToolFunc(core.ToolDef{Name: n, InputSchema: map[string]any{"type": "object"}}, func(context.Context, map[string]any) (*core.ToolResult, error) {
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "used " + n}}}, nil
		})
		if err != nil {
			return nil, err
		}
	}
	return src, nil
}

func (e *penTools) SetConnections(conns map[string]ConnectionConfig, active func() string) error {
	e.conns, e.active = conns, active
	return e.err
}

func (e *penTools) ToolsFor(connection string, tools []core.ToolDef) []core.ToolDef {
	want := map[string]string{"local": "pen", "cloud": "brush"}[connection]
	var out []core.ToolDef
	for _, d := range tools {
		if d.Name == want {
			d.Description = "for " + connection
			out = append(out, d)
		}
	}
	return out
}

func artApp(t *testing.T, routes []StepRoute, scripts map[string][]chakratest.StubTurn, exts ...Extension) (*App, map[string]*chakratest.StubProvider) {
	t.Helper()
	cfg := testConfig(startTestServer(t).URL)
	cfg.Connections = twoConn()
	cfg.Connections.StepRoutes = routes
	build, built := routingBuilder(scripts)
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProviderBuilder(build), WithExtension(exts...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app, built
}

// artOffered is the names of one request's tools, without the test server's.
func artOffered(req agent.ProviderRequest) []string {
	var out []string
	for _, d := range req.Tools {
		if strings.Contains(d.Name, "pen") || strings.Contains(d.Name, "brush") {
			out = append(out, d.Name+" "+d.Description)
		}
	}
	return out
}

func useBrush() chakratest.StubTurn {
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "b1", Name: "brush", Args: core.NewRawJSON([]byte(`{}`))}}}
}

func TestProviderSwitchChangesTheToolsOffered(t *testing.T) {
	ext := &penTools{tools: []string{"pen", "brush"}}
	app, built := artApp(t, nil, map[string][]chakratest.StubTurn{
		"local": {{Text: "hi"}}, "cloud": {useBrush(), {Text: "done"}},
	}, ext)
	ctx := context.Background()
	if err := app.RunTurn(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if got := artOffered(built["local"].Requests()[0]); !slices.Equal(got, []string{"pen for local"}) {
		t.Errorf("local was offered %q", got)
	}
	if err := app.SwitchProvider("cloud"); err != nil {
		t.Fatal(err)
	}
	if err := app.RunTurn(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	reqs := built["cloud"].Requests()
	if got := artOffered(reqs[0]); !slices.Equal(got, []string{"brush for cloud"}) {
		t.Errorf("cloud was offered %q", got)
	}
	if last := reqs[1].Messages[len(reqs[1].Messages)-1]; last.Text != "used brush" {
		t.Errorf("the brush call came back as %q", last.Text)
	}
	if len(ext.conns) != 2 || ext.active() != "cloud" {
		t.Errorf("the extension has %d connections and active %q", len(ext.conns), ext.active())
	}
	res, err := app.Dispatch(ctx, "/tools")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Tools {
		if d.Name == "pen" {
			t.Error("/tools lists pen, which cloud isn't offered")
		}
	}
}

func TestARoutedStepGetsItsOwnConnectionsTools(t *testing.T) {
	app, built := artApp(t, []StepRoute{{FromStep: 2, Connection: "cloud"}}, map[string][]chakratest.StubTurn{
		"local": {echoCall()}, "cloud": {useBrush(), {Text: "done"}},
	}, &penTools{tools: []string{"pen", "brush"}})
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := artOffered(built["local"].Requests()[0]); !slices.Equal(got, []string{"pen for local"}) {
		t.Errorf("step 1 was offered %q", got)
	}
	reqs := built["cloud"].Requests()
	if got := artOffered(reqs[0]); !slices.Equal(got, []string{"brush for cloud"}) {
		t.Errorf("step 2 was offered %q", got)
	}
	if last := reqs[1].Messages[len(reqs[1].Messages)-1]; last.Text != "used brush" {
		t.Errorf("the brush call came back as %q", last.Text)
	}
}

// Tool search hides servers' tools until the model looks for them, and never
// an extension's. Both stages narrow the same list, so they are tested
// together.
func TestConnectionToolsWorkWithToolSearch(t *testing.T) {
	cfg := testConfig(startTestServer(t).URL)
	cfg.Connections = twoConn()
	cfg.ToolSearch = &ToolSearchConfig{}
	build, built := routingBuilder(map[string][]chakratest.StubTurn{"local": {{Text: "hi"}}})
	app, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProviderBuilder(build), WithExtension(&penTools{tools: []string{"pen", "brush"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.RunTurn(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range built["local"].Requests()[0].Tools {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "pen") || slices.Contains(names, "brush") || slices.Contains(names, "echo") || !slices.Contains(names, agent.SearchToolsName) {
		t.Errorf("tools = %v, want pen and search_tools, without brush or the server's echo", names)
	}
}

func TestNarrowKeepsOtherSourcesAndQualifiedNames(t *testing.T) {
	def := func(n string) core.ToolDef { return core.ToolDef{Name: n} }
	ct := connectionTools{source: "art", ext: &penTools{}}
	got := narrow(ct, "local", []core.ToolDef{def("pen"), def("brush")},
		[]core.ToolDef{def("echo"), def("art/pen"), def("brush"), def("other/pen")})
	var names []string
	for _, d := range got {
		names = append(names, d.Name)
	}
	if want := []string{"echo", "art/pen", "other/pen"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestABadConnectionSettingFailsNewApp(t *testing.T) {
	cfg := testConfig(startTestServer(t).URL)
	cfg.Connections = twoConn()
	_, err := NewApp(cfg, io.Discard, strings.NewReader(""), WithProviderBuilder(stubBuilder(t)), WithExtension(&penTools{err: errors.New("no such tool")}))
	if err == nil || !strings.Contains(err.Error(), `extension "art": no such tool`) {
		t.Errorf("err = %v", err)
	}
}
