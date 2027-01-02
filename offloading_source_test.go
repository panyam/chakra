package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/panyam/mcpkit/core"
)

// scriptedSource is a ToolSource whose Call returns a fixed result, for
// driving OffloadingSource without a real MCP server.
type scriptedSource struct {
	def    core.ToolDef
	result core.ToolResult
	err    error
}

func (s *scriptedSource) Tools(context.Context) ([]core.ToolDef, error) {
	return []core.ToolDef{s.def}, nil
}
func (s *scriptedSource) Call(context.Context, string, map[string]any) (*core.ToolResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	r := s.result
	return &r, nil
}

func newOffloader(t *testing.T, result core.ToolResult, cfg OffloadConfig) (*OffloadingSource, *memBlobs) {
	t.Helper()
	store := newMemBlobs()
	src := &scriptedSource{def: core.ToolDef{Name: "dump"}, result: result}
	return NewOffloadingSource(src, store.run, cfg), store
}

func callDump(t *testing.T, o *OffloadingSource) *core.ToolResult {
	t.Helper()
	res, err := o.Call(context.Background(), "dump", nil)
	if err != nil {
		t.Fatalf("Call(dump): %v", err)
	}
	return res
}

func TestOffloadingSource_SmallResultInlineUnchanged(t *testing.T) {
	o, store := newOffloader(t, textResult("short"), OffloadConfig{Threshold: 100})
	res := callDump(t, o)
	if toolResultText(res) != "short" {
		t.Fatalf("small result was altered: %q", toolResultText(res))
	}
	// nothing stored
	if store.count() != 0 {
		t.Fatal("small result should not have been offloaded")
	}
}

func TestOffloadingSource_LargeResultStubbedAndStored(t *testing.T) {
	big := strings.Repeat("x", 5000)
	o, store := newOffloader(t, textResult(big), OffloadConfig{Threshold: 4096, PreviewLen: 20})
	res := callDump(t, o)
	stub := toolResultText(res)

	if strings.Contains(stub, big) {
		t.Fatal("stub still contains the full payload")
	}
	if !strings.Contains(stub, "5000B") || !strings.Contains(stub, ReadToolResultName) {
		t.Fatalf("stub missing size or retrieval instruction: %q", stub)
	}
	// preview is bounded
	if strings.Count(stub, "x") > 20+2 {
		t.Fatalf("preview exceeded PreviewLen: %q", stub)
	}

	// the ref in the stub resolves to the full result
	ref := extractRef(t, stub)
	res2, found, err := store.run(context.Background()).OffloadedResult(context.Background(), ref)
	if err != nil || !found {
		t.Fatalf("stored ref %q not found: %v", ref, err)
	}
	if toolResultText(&res2) != big {
		t.Fatal("stored result does not match the original payload")
	}
}

// TestOffloadingSource_StubIsFaithful pins log fidelity. The model gets a stub
// back, and a persisted RoleTool message holds exactly the same bytes. So
// resume replays what the model saw.
func TestOffloadingSource_StubIsFaithful(t *testing.T) {
	o, _ := newOffloader(t, textResult(strings.Repeat("y", 5000)), OffloadConfig{})
	res := callDump(t, o)
	if res.IsError {
		t.Fatal("stub marked IsError")
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("stub is not a single text content: %+v", res.Content)
	}
	if res.StructuredContent != nil {
		t.Fatal("stub leaked structured content (should live in the blob only)")
	}
}

func TestOffloadingSource_ErrorResultStaysInline(t *testing.T) {
	big := strings.Repeat("z", 5000)
	o, store := newOffloader(t, core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: big}}}, OffloadConfig{Threshold: 100})
	res := callDump(t, o)
	if !res.IsError || toolResultText(res) != big {
		t.Fatal("error result was offloaded; errors must stay inline")
	}
	_ = store
}

func TestOffloadingSource_PerToolPinnedInline(t *testing.T) {
	big := strings.Repeat("q", 5000)
	o, _ := newOffloader(t, textResult(big), OffloadConfig{
		Threshold:        100,
		PerToolThreshold: map[string]int{"dump": 0},
	})
	if toolResultText(callDump(t, o)) != big {
		t.Fatal("per-tool pin (threshold 0) should keep the result inline")
	}
}

func TestOffloadingSource_ReadWindowAndGrep(t *testing.T) {
	lines := []string{"alpha 1", "beta 2", "alpha 3", "gamma 4"}
	payload := strings.Join(lines, "\n") + strings.Repeat(" tail", 2000)
	o, _ := newOffloader(t, textResult(payload), OffloadConfig{Threshold: 100, PreviewLen: 10})
	stub := toolResultText(callDump(t, o))
	ref := extractRef(t, stub)

	// grep
	grep, err := o.Call(context.Background(), ReadToolResultName, map[string]any{"ref": ref, "pattern": "^alpha"})
	if err != nil {
		t.Fatalf("read grep: %v", err)
	}
	gt := toolResultText(grep)
	if !strings.Contains(gt, "alpha 1") || !strings.Contains(gt, "alpha 3") || strings.Contains(gt, "beta") {
		t.Fatalf("grep returned wrong lines: %q", gt)
	}

	// window
	win, err := o.Call(context.Background(), ReadToolResultName, map[string]any{"ref": ref, "offset": float64(0), "limit": float64(5)})
	if err != nil {
		t.Fatalf("read window: %v", err)
	}
	wt := toolResultText(win)
	if !strings.HasPrefix(wt, "alpha") || !strings.Contains(wt, "more chars") {
		t.Fatalf("window did not return a bounded prefix with continuation: %q", wt)
	}
}

func TestOffloadingSource_ReadUnknownRefGraceful(t *testing.T) {
	o, _ := newOffloader(t, textResult("x"), OffloadConfig{})
	res, err := o.Call(context.Background(), ReadToolResultName, map[string]any{"ref": "res:gone"})
	if err != nil {
		t.Fatalf("read unknown ref errored instead of degrading: %v", err)
	}
	if res.IsError {
		t.Fatal("unknown ref should be a graceful non-error answer")
	}
	if !strings.Contains(toolResultText(res), "no longer available") {
		t.Fatalf("unexpected graceful message: %q", toolResultText(res))
	}
}

func TestOffloadingSource_ToolsIncludesReadTool(t *testing.T) {
	o, _ := newOffloader(t, textResult("x"), OffloadConfig{})
	defs, err := o.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	if !contains(names, "dump") || !contains(names, ReadToolResultName) {
		t.Fatalf("Tools() = %v, want both dump and %s", names, ReadToolResultName)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// extractRef pulls the "res:xxxx" token out of a stub.
func extractRef(t *testing.T, stub string) string {
	t.Helper()
	i := strings.Index(stub, "res:")
	if i < 0 {
		t.Fatalf("no ref in stub: %q", stub)
	}
	end := i + 4
	for end < len(stub) && isHexish(stub[end]) {
		end++
	}
	return stub[i:end]
}

func isHexish(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')
}

// The two fixtures under testdata/ are real captured `go test` output from
// this module. One run used -v and one didn't, and each has a single genuine
// failure. We need real output because go test decides where a failure's
// detail goes relative to the line a caller can grep for. We didn't choose
// that placement, and it differs between the two modes.
const (
	verboseFixture = "testdata/gotest_verbose_fail.txt"
	plainFixture   = "testdata/gotest_plain_fail.txt"
)

// TestReadToolResult_GrepContextRecoversFailureDetail is the regression for
// chakra#41. Grepping "--- FAIL" finds which test failed and never why. In
// -v output the assertion is printed ABOVE that marker, and without -v it is
// printed BELOW. So context has to be two-sided to reach both.
func TestReadToolResult_GrepContextRecoversFailureDetail(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
		detail  string // the assertion text, on a line the pattern cannot match
		side    string
	}{
		{"verbose, detail above the marker", verboseFixture, `filter let "secret_tool" through`, "above"},
		{"plain, detail below the marker", plainFixture, `recall returned "alpha", want "beta"`, "below"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(tc.fixture)
			if err != nil {
				t.Fatal(err)
			}
			o, _ := newOffloader(t, textResult(string(raw)), OffloadConfig{Threshold: 1})
			ref := extractRef(t, toolResultText(callDump(t, o)))

			grep := func(ctxLines int) string {
				args := map[string]any{"ref": ref, "pattern": "--- FAIL"}
				if ctxLines > 0 {
					args["context"] = float64(ctxLines)
				}
				res, err := o.Call(context.Background(), ReadToolResultName, args)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				return toolResultText(res)
			}

			// Without context the caller learns the test name and nothing
			// actionable. This half is the bug, and it must keep failing
			// if someone "helpfully" makes context default to non-zero.
			bare := grep(0)
			if !strings.Contains(bare, "--- FAIL") {
				t.Fatalf("grep did not even find the marker: %q", bare)
			}
			if strings.Contains(bare, tc.detail) {
				t.Fatalf("context=0 should not reach the detail %s the marker, got %q", tc.side, bare)
			}

			// With context it reaches the assertion, whichever side it is on.
			withCtx := grep(2)
			if !strings.Contains(withCtx, tc.detail) {
				t.Fatalf("context=2 should have reached the detail %s the marker, got %q", tc.side, withCtx)
			}
		})
	}
}

func TestGrepLines_MergesOverlappingAndSeparatesDistantBlocks(t *testing.T) {
	lines := []string{
		"0 hit", "1", "2 hit", // two hits close enough that ctx=1 overlaps
		"3", "4", "5", "6", "7", "8", "9",
		"10 hit", // far away: its own block
	}
	got := grepText(t, lines, regexp.MustCompile("hit"), 1, 0, "res:x", "hit")

	// The first two hits merge into one contiguous run, so no separator
	// appears between them and line 1 is not emitted twice.
	if strings.Count(got, "1\n") != 1 {
		t.Fatalf("overlapping windows should merge, not repeat lines: %q", got)
	}
	if n := strings.Count(got, "\n--\n"); n != 1 {
		t.Fatalf("want exactly one separator between the two distant blocks, got %d: %q", n, got)
	}
	// The gap itself must not be included.
	if strings.Contains(got, "5") || strings.Contains(got, "7") {
		t.Fatalf("lines outside every context window leaked in: %q", got)
	}
}

func TestGrepLines_BoundedByLimit(t *testing.T) {
	var lines []string
	for i := range 500 {
		lines = append(lines, fmt.Sprintf("line %d hit", i))
	}
	got := grepText(t, lines, regexp.MustCompile("hit"), 0, 10, "res:x", "hit")

	body, _, _ := strings.Cut(got, "… ")
	if n := len(strings.Split(strings.TrimSpace(body), "\n")); n > 10 {
		t.Fatalf("limit=10 returned %d lines: %q", n, body)
	}
	if !strings.Contains(got, "not shown") {
		t.Fatalf("truncation must be stated, got %q", got)
	}

	// The default bound applies when the caller sets no limit. Offloading just
	// removed the payload, and the bound stops a loose pattern from
	// re-inlining all of it.
	unbounded := grepText(t, lines, regexp.MustCompile("hit"), 0, 0, "res:x", "hit")
	if n := strings.Count(unbounded, "\n"); n > defaultGrepMaxLines+1 {
		t.Fatalf("unbounded grep returned %d lines, want <= %d", n, defaultGrepMaxLines)
	}
}

func TestGrepLines_ContextClampsAtEdges(t *testing.T) {
	lines := []string{"first hit", "middle", "last hit"}
	got := grepText(t, lines, regexp.MustCompile("hit"), 50, 0, "res:x", "hit")
	if !strings.Contains(got, "first hit") || !strings.Contains(got, "last hit") {
		t.Fatalf("context past both ends should clamp, not drop: %q", got)
	}
}

func TestGrepLines_NoMatchIsGraceful(t *testing.T) {
	got := grepText(t, []string{"a", "b"}, regexp.MustCompile("zzz"), 3, 0, "res:x", "zzz")
	if !strings.Contains(got, "no lines") {
		t.Fatalf("want the graceful no-match answer, got %q", got)
	}
}

// TestReadToolResult_AutoAllowedUnderReadOnlyAuto is the regression for #99.
// Without readOnlyHint, read_tool_result went to the approver on every call.
// On a host with nobody answering, such as agentweb over Connect, each call
// was declined. An offloaded result could never be read back.
func TestReadToolResult_AutoAllowedUnderReadOnlyAuto(t *testing.T) {
	o, _ := newOffloader(t, textResult(strings.Repeat("x", 9000)+"needle"), OffloadConfig{Threshold: 1000})
	ref := extractRef(t, toolResultText(callDump(t, o)))

	asks := 0
	gate := NewTieredApproval(WithDefaultMode(ModeReadOnlyAuto), WithAsk(func(context.Context, ToolCallInfo) (bool, error) {
		asks++
		return false, nil
	}))
	p := NewStubProvider(
		StubTurn{ToolCalls: []ToolCall{{ID: "c1", Name: ReadToolResultName,
			Args: core.NewRawJSON(json.RawMessage(`{"ref":"` + ref + `","pattern":"needle"}`))}}},
		StubTurn{Text: "ok"})
	r, err := NewRunner(RunnerConfig{Provider: p, Tools: o, ToolMiddleware: []ToolMiddleware{gate.WrapToolCall}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if asks != 0 {
		t.Fatalf("approver consulted %d time(s) for read_tool_result, want 0", asks)
	}
	reqs := p.Requests()
	msgs := reqs[len(reqs)-1].Messages
	if got := msgs[len(msgs)-1]; got.Role != RoleTool || !strings.Contains(got.Text, "needle") {
		t.Fatalf("read_tool_result did not return the stored text: %+v", got)
	}
}

func TestOffloadedRef(t *testing.T) {
	text := func(s string) *core.ToolResult {
		return &core.ToolResult{Content: []core.Content{{Type: "text", Text: s}}}
	}
	o := &OffloadingSource{cfg: OffloadConfig{PreviewLen: 5}}
	for _, seen := range []bool{false, true} {
		if ref, ok := OffloadedRef(text(o.textStub("res:ab12", "a long result", 13, seen))); !ok || ref != "res:ab12" {
			t.Errorf("stub (seen %v) = %q, %v", seen, ref, ok)
		}
	}
	for _, res := range []*core.ToolResult{nil, {}, text("plain"), text("see [tool result 13B, stored as res:ab12]\n")} {
		if ref, ok := OffloadedRef(res); ok {
			t.Errorf("OffloadedRef(%+v) = %q, want none", res, ref)
		}
	}
}

// TestReadToolResult_IsBounded is the regression for #826. A search matched
// one minified line of 1.1 MB, the whole line joined the conversation, and the
// turn failed for context size.
func TestReadToolResult_IsBounded(t *testing.T) {
	long := strings.Repeat("x", 600_000) + "needle" + strings.Repeat("y", 500_000)
	many := strings.Repeat("needle "+strings.Repeat("z", 600)+"\n", 300)
	for _, tc := range []struct {
		name, text string
		args       map[string]any
		want       []string
	}{
		{"one long line", long, map[string]any{"pattern": "needle"}, []string{"needle", "of 1100006 chars", "offset=599"}},
		{"a match at the start", "needle" + long[600_006:], map[string]any{"pattern": "needle"}, []string{"needle", "of 500006 chars"}},
		{"a match at the end", long[:600_006], map[string]any{"pattern": "needle"}, []string{"needle", "of 600006 chars"}},
		{"a long match", long, map[string]any{"pattern": "x+needle"}, []string{"of 1100006 chars"}},
		{"a long line as context", "a hit\n" + long, map[string]any{"pattern": "a hit", "context": 1}, []string{"a hit", "of 1100006 chars"}},
		{"many long lines", many, map[string]any{"pattern": "needle", "limit": 100_000}, []string{"not shown", "narrow the pattern"}},
		{"a window with a huge limit", long, map[string]any{"limit": 2_000_000}, []string{"more chars; call again with offset=20000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newOffloader(t, textResult(tc.text), OffloadConfig{Threshold: 1000})
			tc.args["ref"] = extractRef(t, toolResultText(callDump(t, o)))
			res, err := o.Call(context.Background(), ReadToolResultName, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			got := toolResultText(res)
			if len(got) > maxReadChars+500 {
				t.Fatalf("returned %d chars, want about %d at most", len(got), maxReadChars)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("want %q in %.700q", w, got)
				}
			}
		})
	}
}

// The offset in a cut line has to lead back to the match, also when earlier
// lines and multi-byte characters come before it.
func TestReadToolResult_ACutLineSaysWhereToRead(t *testing.T) {
	text := "first\n" + strings.Repeat("é", 3000) + "needle" + strings.Repeat("é", 3000)
	o, _ := newOffloader(t, textResult(text), OffloadConfig{Threshold: 1000})
	ref := extractRef(t, toolResultText(callDump(t, o)))
	read := func(args map[string]any) string {
		args["ref"] = ref
		res, err := o.Call(context.Background(), ReadToolResultName, args)
		if err != nil {
			t.Fatal(err)
		}
		return toolResultText(res)
	}
	found := read(map[string]any{"pattern": "needle"})
	if !utf8.ValidString(found) {
		t.Fatalf("a cut split a character: %q", found)
	}
	m := regexp.MustCompile(`offset=(\d+)`).FindStringSubmatch(found)
	if m == nil {
		t.Fatalf("no offset in %q", found)
	}
	at, _ := strconv.Atoi(m[1])
	if window := read(map[string]any{"offset": at, "limit": maxGrepLine}); !strings.Contains(window, "needle") {
		t.Fatalf("offset %d doesn't show the match: %q", at, window)
	}
}

func grepText(t *testing.T, lines []string, re *regexp.Regexp, ctx, limit int, ref, pattern string) string {
	t.Helper()
	out, err := grepLines(strings.NewReader(strings.Join(lines, "\n")), re, ctx, limit, ref, pattern)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readCounter counts the bytes that reads take from a store. plain hides Seek,
// as a store over a network would.
type readCounter struct {
	BlobStore
	plain bool
	read  int64
}

func (c *readCounter) GetBlob(ctx context.Context, req GetBlobRequest) (GetBlobResponse, error) {
	got, err := c.BlobStore.GetBlob(ctx, req)
	if got.Found {
		body := countedBody{got.Body, c}
		got.Body = body
		if s, ok := body.ReadCloser.(io.Seeker); ok && !c.plain {
			got.Body = seekingBody{body, s}
		}
	}
	return got, err
}

type countedBody struct {
	io.ReadCloser
	c *readCounter
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.c.read += int64(n)
	return n, err
}

type seekingBody struct {
	countedBody
	io.Seeker
}

func TestABigResultIsReadWithoutLoadingIt(t *testing.T) {
	line := strings.Repeat("x", 99) + "\n"
	big := strings.Repeat(line, 20_000) + "needle\n" + strings.Repeat(line, 20_000)
	result := core.ToolResult{Content: []core.Content{{Type: "text", Text: big}}, StructuredContent: map[string]any{"ok": true}}
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("plain=%v", plain), func(t *testing.T) {
			store := &readCounter{BlobStore: newMemBlobs(), plain: plain}
			run := RunBlobs{Store: store, RunID: "r"}
			o := NewOffloadingSource(&scriptedSource{def: core.ToolDef{Name: "dump"}, result: result}, func(context.Context) RunBlobs { return run }, OffloadConfig{})
			ref := extractRef(t, toolResultText(callDump(t, o)))
			read := func(args map[string]any) string {
				args["ref"] = ref
				res, err := o.Call(context.Background(), ReadToolResultName, args)
				if err != nil || res.IsError {
					t.Fatalf("%v %+v", err, res)
				}
				return toolResultText(res)
			}

			store.read = 0
			if got := read(map[string]any{"offset": 2_000_000, "limit": 6}); !strings.HasPrefix(got, "needle\n… (2000001 more chars; call again with offset=2000006)") {
				t.Errorf("window = %q", got)
			}
			if !plain && store.read > 1000 {
				t.Errorf("a read of 6 characters took %d bytes from the store", store.read)
			}
			if got := read(map[string]any{"pattern": "needle"}); got != "needle" {
				t.Errorf("search = %q", got)
			}
			if got := read(map[string]any{"offset": len(big)}); !strings.Contains(got, "past the end") {
				t.Errorf("past the end = %q", got)
			}
			if again := toolResultText(callDump(t, o)); extractRef(t, again) != ref || !strings.Contains(again, "identical to an earlier result") {
				t.Errorf("the same result again = %.300q", again)
			}
			full, found, err := run.OffloadedResult(context.Background(), ref)
			if err != nil || !found || toolResultText(&full) != big || full.StructuredContent == nil {
				t.Errorf("the full result came back changed: found %v, %v", found, err)
			}
		})
	}
}
