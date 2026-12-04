package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// fullExt contributes to every seam at once. The contract exists for this
// case. A feature is one thing with five facets, not five registrations.
type fullExt struct {
	BaseExtension
	name    string
	sawTool bool
}

func (e *fullExt) Name() string { return e.name }

func (e *fullExt) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "ext_ping", "pings", func(context.Context, struct{}) (string, error) {
		e.sawTool = true
		return "pong", nil
	})
	return src, err
}

func (e *fullExt) Middleware() []agent.ToolMiddleware {
	return []agent.ToolMiddleware{agent.AfterToolCall(
		func(_ context.Context, _ agent.ToolCallInfo, res *core.ToolResult) (*core.ToolResult, error) {
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "[wrapped]"}}}, nil
		})}
}

func (e *fullExt) PromptSections() []PromptSection {
	return []PromptSection{PromptSectionFunc(func(context.Context) string { return "EXT PROMPT" })}
}

func (e *fullExt) Commands() []*Command {
	return []*Command{{Name: "extcmd", Help: "an extension command",
		Run: func(context.Context, string) (CmdResult, error) {
			return CmdResult{Kind: CmdMessage, Message: "ran"}, nil
		}}}
}

func (e *fullExt) ContextStages() []ContextStage {
	return []ContextStage{{Name: "ext.note", Run: func(_ context.Context, msgs []agent.Message) []agent.Message {
		return weaveBeforeUser(msgs, []string{"EXT CONTEXT"})
	}}}
}

func (e *fullExt) InputTransforms() []InputTransform {
	return []InputTransform{func(_ context.Context, in string) (string, error) {
		return in + " [expanded]", nil
	}}
}

// minimalExt contributes nothing but a name, proving BaseExtension makes every
// other seam genuinely optional.
type minimalExt struct{ BaseExtension }

func (minimalExt) Name() string { return "minimal" }

func extApp(t *testing.T, stub *chakratest.StubProvider, exts ...Extension) *App {
	t.Helper()
	ts := startTestServer(t)
	app, err := NewApp(testConfig(ts.URL), &strings.Builder{}, strings.NewReader(""),
		WithProvider(stub), WithExtension(exts...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app
}

// TestExtensionContributesEverySeam is the acceptance: one registration wires
// tools, middleware, a prompt section, a command, and a context stage.
func TestExtensionContributesEverySeam(t *testing.T) {
	ext := &fullExt{name: "full"}
	stub := chakratest.NewStubProvider(
		chakratest.StubTurn{ToolCalls: []agent.ToolCall{{
			ID: "c1", Name: "ext_ping", Args: core.NewRawJSON(json.RawMessage(`{}`)),
		}}},
		chakratest.StubTurn{Text: "done"},
	)
	app := extApp(t, stub, ext)

	// Tools
	defs, err := app.sources.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, d := range defs {
		if strings.Contains(d.Name, "ext_ping") {
			found = true
		}
	}
	if !found {
		t.Fatalf("extension tool not registered: %v", defs)
	}

	// Command
	if _, ok := app.commands.Lookup("extcmd"); !ok {
		t.Fatal("extension command not registered")
	}

	// Prompt section
	if got := app.promptBuilder.Build(context.Background()); !strings.Contains(got, "EXT PROMPT") {
		t.Fatalf("extension prompt section missing:\n%s", got)
	}

	// Context stage, declared last so it sits closest to the user message.
	names := app.context.stageNames()
	if names[len(names)-1] != "ext.note" {
		t.Fatalf("stage order = %v, want ext.note last", names)
	}

	// This checks the middleware and the input transform. The tool ran, its
	// result reached the model rewritten, and the model saw the expansion as
	// its input, not the raw text. Both are asserted from the requests, so
	// this runs first.
	if err := app.RunTurn(context.Background(), "ping"); err != nil {
		t.Fatal(err)
	}
	if !ext.sawTool {
		t.Fatal("extension tool was never dispatched")
	}
	// The expansion replaces the user message, so the model reads it as the
	// turn's own input rather than as a separate block.
	if got := lastUserText(t, stub.Requests()[0]); got != "ping [expanded]" {
		t.Fatalf("model saw user message %q, want the expansion %q", got, "ping [expanded]")
	}
	// Find by role. The context stage adds a message, so a fixed index would
	// tie this assertion to the number of configured producers.
	var toolText string
	for _, m := range stub.Requests()[1].Messages {
		if m.Role == agent.RoleTool {
			toolText = m.Text
		}
	}
	if toolText != "[wrapped]" {
		t.Fatalf("extension middleware did not wrap the result: %q", toolText)
	}
}

// TestExtensionContextStageReachesTheModel pins that a context stage's block
// appears in the per-turn view, before the user's message.
func TestExtensionContextStageReachesTheModel(t *testing.T) {
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"})
	app := extApp(t, stub, &fullExt{name: "full"})

	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	msgs := stub.Requests()[0].Messages
	if len(msgs) < 2 {
		t.Fatalf("expected the injected block plus the user message, got %d", len(msgs))
	}
	if msgs[len(msgs)-2].Text != "EXT CONTEXT" || msgs[len(msgs)-1].Text != "hello [expanded]" {
		t.Fatalf("context stage did not weave before the user message: %+v", msgs)
	}
}

// stageOnlyExt contributes a context stage and no input transform, so the
// user's message reaches the stage and the model verbatim.
type stageOnlyExt struct{ BaseExtension }

func (stageOnlyExt) Name() string { return "stage-only" }

func (stageOnlyExt) ContextStages() []ContextStage {
	return []ContextStage{{Name: "only.note", Run: func(_ context.Context, msgs []agent.Message) []agent.Message {
		return weaveBeforeUser(msgs, []string{"ONLY CONTEXT"})
	}}}
}

// TestContextStageIsUnaffectedWhenNoTransformIsRegistered pins where the
// input transform applies. It rewrites the user's message ahead of the
// pipeline, and nothing else. So with no transform registered, a stage sees
// the turn unexpanded. An extension that registers a stage and no transform
// must see exactly the text the user typed.
func TestContextStageIsUnaffectedWhenNoTransformIsRegistered(t *testing.T) {
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"})
	app := extApp(t, stub, stageOnlyExt{})

	if err := app.RunTurn(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	msgs := stub.Requests()[0].Messages
	if len(msgs) < 2 {
		t.Fatalf("expected the injected block plus the user message, got %d", len(msgs))
	}
	if msgs[len(msgs)-2].Text != "ONLY CONTEXT" || msgs[len(msgs)-1].Text != "hello" {
		t.Fatalf("a turn with no transform registered was rewritten: %+v", msgs)
	}
	for _, m := range app.history {
		if m.Role == agent.RoleUser && m.Text != "hello" {
			t.Fatalf("history user message = %q, want the input unchanged", m.Text)
		}
	}
}

// TestExtensionContextStageIsTransient pins that a stage's block is per-turn.
// Writing it into history would re-inject it every turn afterwards.
func TestExtensionContextStageIsTransient(t *testing.T) {
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "one"}, chakratest.StubTurn{Text: "two"})
	app := extApp(t, stub, &fullExt{name: "full"})

	if err := app.RunTurn(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	for _, m := range app.history {
		if m.Text == "EXT CONTEXT" {
			t.Fatal("a transient context stage was written into history")
		}
	}
}

// TestBaseExtensionMakesSeamsOptional pins that an extension contributing only
// a name constructs cleanly and adds nothing.
func TestBaseExtensionMakesSeamsOptional(t *testing.T) {
	app := extApp(t, chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"}), minimalExt{})
	if got := app.context.stageNames(); got[len(got)-1] == "ext.note" {
		t.Fatal("minimal extension contributed a stage")
	}
	if err := app.RunTurn(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
}

// TestExtensionDuplicateNameFails pins that two extensions claiming one name
// fail construction rather than one silently winning the tool namespace.
func TestExtensionDuplicateNameFails(t *testing.T) {
	ts := startTestServer(t)
	_, err := NewApp(testConfig(ts.URL), &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"})),
		WithExtension(&fullExt{name: "dup"}, &fullExt{name: "dup"}))
	if err == nil {
		t.Fatal("duplicate extension names must fail construction")
	}
	if !strings.Contains(err.Error(), "duplicate extension") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

// TestExtensionCommandCollisionFails pins that an extension cannot shadow a
// built-in command. Register overwrites silently, so construction has to
// refuse the extension before it reaches the registry. Otherwise the shadowed
// /command fails when someone uses it, far from the cause.
func TestExtensionCommandCollisionFails(t *testing.T) {
	ts := startTestServer(t)
	_, err := NewApp(testConfig(ts.URL), &strings.Builder{}, strings.NewReader(""),
		WithProvider(chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"})),
		WithExtension(&collidingExt{}))
	if err == nil {
		t.Fatal("an extension shadowing a built-in command must fail construction")
	}
	if !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

type collidingExt struct{ BaseExtension }

func (collidingExt) Name() string { return "collider" }
func (collidingExt) Commands() []*Command {
	return []*Command{{Name: "tools", Help: "shadows the built-in"}}
}

// turnExt counts TurnStart calls and can fail on demand.
type turnExt struct {
	BaseExtension
	starts int
	fail   error
}

func (turnExt) Name() string { return "turns" }

func (e *turnExt) TurnStart(context.Context) error {
	e.starts++
	return e.fail
}

// TestTurnStartRunsOncePerTurn is the wiring acceptance for the lifecycle
// seam. Extension had no per-turn hook before this. An extension with
// turn-scoped state had to abuse a ContextStage for its side effect.
func TestTurnStartRunsOncePerTurn(t *testing.T) {
	ext := &turnExt{}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "one"}, chakratest.StubTurn{Text: "two"})
	app := extApp(t, stub, ext)

	for i := 1; i <= 2; i++ {
		if err := app.RunTurn(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		if ext.starts != i {
			t.Fatalf("after %d turns, TurnStart ran %d times", i, ext.starts)
		}
	}
}

// TestTurnStartErrorAbortsBeforeHistory pins that a failed start leaves
// nothing half-done. If the turn never ran, the user's message must not be
// in history.
func TestTurnStartErrorAbortsBeforeHistory(t *testing.T) {
	ext := &turnExt{fail: errors.New("no space left")}
	stub := chakratest.NewStubProvider(chakratest.StubTurn{Text: "unreachable"})
	app := extApp(t, stub, ext)

	before := len(app.history)
	err := app.RunTurn(context.Background(), "hi")
	if err == nil {
		t.Fatal("a TurnStart failure should abort the turn")
	}
	if !strings.Contains(err.Error(), "turns") {
		t.Fatalf("error should name the extension, got %v", err)
	}
	if len(app.history) != before {
		t.Fatalf("history grew by %d despite the abort", len(app.history)-before)
	}
}

// closeExt records that it was closed, and in what order relative to others.
type closeExt struct {
	BaseExtension
	name  string
	order *[]string
	fail  error
}

func (e *closeExt) Name() string { return e.name }

func (e *closeExt) Close() error {
	*e.order = append(*e.order, e.name)
	return e.fail
}

// TestExtensionCloseRunsInReverseRegistrationOrder pins the teardown half of
// the lifecycle. Registration order is dependency order. In
// surfaces.WorkspaceExtensions, for example, checkpoint comes before the
// tools that it snapshots. Closing forwards would tear a dependency out from
// under its dependent.
func TestExtensionCloseRunsInReverseRegistrationOrder(t *testing.T) {
	var order []string
	app := extApp(t, chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"}),
		&closeExt{name: "first", order: &order},
		&closeExt{name: "second", order: &order},
	)

	app.Close()

	want := []string{"second", "first"}
	if len(order) != len(want) || order[0] != want[0] || order[1] != want[1] {
		t.Fatalf("close order = %v, want %v", order, want)
	}
}

// TestExtensionCloseContinuesPastAFailure pins that a failed Close on one
// extension does not leak the others. A surface calls App.Close last, and
// App.Close has nowhere to report to, so the sweep finishes and logs.
func TestExtensionCloseContinuesPastAFailure(t *testing.T) {
	var order []string
	app := extApp(t, chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"}),
		&closeExt{name: "first", order: &order},
		&closeExt{name: "second", order: &order, fail: errors.New("no")},
	)

	app.Close()

	if len(order) != 2 {
		t.Fatalf("closed %v, want both extensions closed despite the failure", order)
	}
}

// TestExtensionCloseHappensOnce pins that each extension closes once when a
// surface calls Close twice. A deferred Close plus an explicit one does that
// routinely, and every implementation should not have to guard itself.
func TestExtensionCloseHappensOnce(t *testing.T) {
	var order []string
	app := extApp(t, chakratest.NewStubProvider(chakratest.StubTurn{Text: "ok"}), &closeExt{name: "only", order: &order})

	app.Close()
	app.Close()

	if len(order) != 1 {
		t.Fatalf("closed %d times, want 1: %v", len(order), order)
	}
}
