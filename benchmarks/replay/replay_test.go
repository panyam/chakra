package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/surfaces"
	"github.com/panyam/mcpkit/core"
)

// savedRun is a small run on disk: a repo, its base commit, and three saved
// requests. The model edits a.txt, then edits it again with an anchor that
// isn't there, then stops.
type savedRun struct{ repo, base, requests string }

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func call(t *testing.T, id, name string, args any) agent.ToolCall {
	t.Helper()
	raw, err := core.MarshalRawJSON(args)
	if err != nil {
		t.Fatal(err)
	}
	return agent.ToolCall{ID: id, Name: name, Args: raw}
}

func newSavedRun(t *testing.T) savedRun {
	t.Helper()
	dir := t.TempDir()
	r := savedRun{repo: filepath.Join(dir, "origin"), requests: filepath.Join(dir, "1", "requests")}
	ws := filepath.Join(dir, "1", "repo")
	for _, d := range []string{r.repo, ws, r.requests} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{r.repo, ws} {
		if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, r.repo, "init", "-q")
	gitOut(t, r.repo, "add", "-A")
	gitOut(t, r.repo, "commit", "-q", "-m", "base")
	r.base = gitOut(t, r.repo, "rev-parse", "HEAD")

	src, err := files.NewSource(files.Config{Roots: []string{ws}, EditTools: []string{files.EditRanges}})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	tools, _ := src.Tools(context.Background())
	msgs := []agent.Message{{Role: agent.RoleUser, Text: "edit a.txt"}}
	save := func(n int) {
		b, err := json.Marshal(surfaces.SavedRequest{N: n, Model: "m", Request: agent.ProviderRequest{Instructions: "be brief", Messages: msgs, Tools: tools}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.requests, fmt.Sprintf("%04d.json", n)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(c agent.ToolCall) {
		var args map[string]any
		if err := c.Args.Bind(&args); err != nil {
			t.Fatal(err)
		}
		res, err := src.Call(context.Background(), c.Name, args)
		if err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{c}}, agent.Message{Role: agent.RoleTool, ToolCallID: c.ID, Text: resultText(res)})
	}
	save(1)
	answer(call(t, "c1", "edit_file", map[string]any{"path": filepath.Join(ws, "a.txt"), "expect_hash": files.Hash("one\ntwo\nthree\n"),
		"edits": []any{map[string]any{"after": "two", "new": "two and a half"}}}))
	save(2)
	answer(call(t, "c2", "edit_file", map[string]any{"path": "a.txt", "expect_hash": files.Hash(afterFirst), "edits": []any{map[string]any{"from": "nope", "to": "three", "new": "x"}}}))
	save(3)
	// The exercise deletes its worktree when a task ends.
	if err := os.RemoveAll(ws); err != nil {
		t.Fatal(err)
	}
	return r
}

const afterFirst = "one\ntwo\ntwo and a half\nthree\n"

func (r savedRun) args(more ...string) []string {
	return append([]string{"-requests", r.requests, "-repo", r.repo, "-base", r.base}, more...)
}

func TestTheListShowsEachChangeAndWhatTheToolSaid(t *testing.T) {
	r := newSavedRun(t)
	var out bytes.Buffer
	if err := run(context.Background(), r.args(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"   1  ~1k tokens  ok\n      edit_file: edited a.txt, 1 edit(s) applied", "   2  ~1k tokens  ok\n      edit_file: a.txt: ", "anchor not found"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the list lacks %q:\n%s", want, out.String())
		}
	}
}

// A shell command can change a file with no edit in the history. Grading
// against the wrong files would blame the model.
func TestAMomentWhoseFilesCantBeRebuiltIsRefused(t *testing.T) {
	r := newSavedRun(t)
	if err := os.WriteFile(filepath.Join(r.repo, "a.txt"), []byte("something else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, r.repo, "commit", "-qam", "other")
	r.base = gitOut(t, r.repo, "rev-parse", "HEAD")
	err := run(context.Background(), r.args("-moments", "2"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "moment 2 can't be graded") {
		t.Errorf("err = %v", err)
	}
}

// liveModel answers over HTTP as a model that only gets the edit right when
// the description tells it to read twice, or when the key is called
// first_line.
func liveModel(t *testing.T) (profile string, calls *atomic.Int64) {
	t.Helper()
	calls = &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		name, edit := "edit_file", map[string]any{"from": "nope", "to": "three", "new": "x"}
		switch {
		case strings.Contains(body, "read twice"):
			edit["from"] = "one"
		case strings.Contains(body, "first_line"):
			edit = map[string]any{"first_line": "one", "to": "three", "new": "x"}
		case !strings.Contains(body, `"from"`):
			edit = map[string]any{"old": "one", "new": "x"}
		}
		if strings.Contains(body, "just look") {
			name = "read_file"
		}
		args, _ := json.Marshal(map[string]any{"path": "a.txt", "expect_hash": files.Hash(afterFirst), "edits": []any{edit}})
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "delta": map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": "x", "type": "function", "function": map[string]any{"name": name, "arguments": string(args)}}}}}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":10}}\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(srv.Close)
	profile = filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(profile, fmt.Appendf(nil, `{"connections":{"active":"m","connections":{"m":{"baseUrl":%q,"model":"m"}}}}`, srv.URL), 0o644); err != nil {
		t.Fatal(err)
	}
	return profile, calls
}

func TestEachVariantIsGradedOnTheFilesOfItsMoment(t *testing.T) {
	r := newSavedRun(t)
	profile, calls := liveModel(t)
	variants := filepath.Join(t.TempDir(), "variants.json")
	if err := os.WriteFile(variants, []byte(`[
		{"name": "description", "tools": {"edit_file": {"description": "read twice"}}},
		{"name": "key", "rename": {"edit_file": {"from": "first_line"}}},
		{"name": "plain", "editTools": ["edit_file"]},
		{"name": "look", "instructions": "just look"}
	]`), 0o644); err != nil {
		t.Fatal(err)
	}
	answersPath := filepath.Join(t.TempDir(), "answers.jsonl")

	var out bytes.Buffer
	if err := run(context.Background(), r.args("-moments", "2", "-variants", variants, "-times", "5"), &out); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || !strings.HasPrefix(out.String(), "25 calls") {
		t.Fatalf("without -live it sent %d calls and printed %q", calls.Load(), out.String())
	}
	out.Reset()
	if err := run(context.Background(), r.args("-moments", "2", "-variants", variants, "-times", "5", "-profile", profile, "-live", "m", "-out", answersPath), &out); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 25 {
		t.Errorf("sent %d calls, want 25", calls.Load())
	}
	var both bytes.Buffer
	if err := run(context.Background(), []string{"-report", answersPath + "," + answersPath}, &both); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(both.String(), "10/10 100%") {
		t.Errorf("a report over two files doesn't add them up:\n%s", both.String())
	}
	b, err := os.ReadFile(answersPath)
	if err != nil {
		t.Fatal(err)
	}
	var answers []answer
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var a answer
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatal(err)
		}
		answers = append(answers, a)
	}
	ts := tallies(answers)
	for name, want := range map[string][5]int{ // wrote, refused, ranges, edits, errors
		unchanged:     {5, 5, 5, 5, 0},
		"description": {5, 0, 5, 5, 0},
		"key":         {5, 0, 5, 5, 0},
		"plain":       {5, 0, 0, 5, 0},
		"look":        {0, 0, 0, 0, 0},
	} {
		got := ts[name]
		if got == nil {
			t.Errorf("%s has no answers", name)
			continue
		}
		if ([5]int{got.wrote, got.refused, got.ranges, got.edits, got.errors}) != want {
			t.Errorf("%s = %+v, want %v", name, *got, want)
		}
	}
	for _, want := range []string{"5/5 100%", "0.008", "look: read_file 5"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAVariantLeavesTheSavedRequestAlone(t *testing.T) {
	reqs, err := surfaces.LoadSavedRequests(newSavedRun(t).requests)
	if err != nil {
		t.Fatal(err)
	}
	req := reqs[1].Request
	before, _ := json.Marshal(req)
	v := variant{Name: "all", Rename: map[string]map[string]string{"edit_file": {"after": "below"}},
		Tools:   map[string]json.RawMessage{"edit_file": json.RawMessage(`{"inputSchema":{"properties":{"edits":{"minItems":null}}}}`)},
		Without: []string{"list_files"}, Instructions: "more"}
	got, err := v.apply(req)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(req)
	if !bytes.Equal(before, after) {
		t.Error("apply changed the request it was given")
	}
	b, _ := json.Marshal(got)
	s := string(b)
	if strings.Contains(s, `"after"`) || strings.Contains(s, "`after`") || !strings.Contains(s, "`below`") || strings.Contains(s, "minItems") || strings.Contains(s, "list_files") || got.Instructions != "be brief\n\nmore" {
		t.Errorf("variant = %s", s)
	}
}

func TestBadVariantsAreRefused(t *testing.T) {
	reqs, err := surfaces.LoadSavedRequests(newSavedRun(t).requests)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`[{"name":"unchanged"}]`, `[{"name":"a"},{"name":"a"}]`, `[{"name":"a","tool":{}}]`,
		`[{"name":"a","without":["nope"]}]`, `[{"name":"a","rename":{"edit_file":{"nope":"x"}}}]`,
		`[{"name":"a","tools":{"edit_file":{"name":"x"}}}]`, `[{"name":"a","editTools":["nope"]}]`,
	} {
		vs, err := readVariants([]byte(body))
		if err == nil {
			_, err = vs[1].apply(reqs[0].Request)
		}
		if err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
}

func TestFisher(t *testing.T) {
	// Fisher's own tea-tasting table, and the exact values for the others.
	for _, c := range []struct {
		a, b, c, d int
		want       float64
	}{{3, 1, 1, 3, 0.4857}, {5, 0, 0, 5, 0.0079}, {2, 8, 2, 8, 1}} {
		if got := fisher(c.a, c.b, c.c, c.d); math.Abs(got-c.want) > 0.0001 {
			t.Errorf("fisher(%d %d %d %d) = %.4f, want %.4f", c.a, c.b, c.c, c.d, got, c.want)
		}
	}
}

// The checked-in variants have to fit the definition edit_file has today.
func TestTheEditRangesVariantsApply(t *testing.T) {
	reqs, err := surfaces.LoadSavedRequests(newSavedRun(t).requests)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("edit-ranges.json")
	if err != nil {
		t.Fatal(err)
	}
	vs, err := readVariants(b)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, v := range vs {
		req, err := v.apply(reqs[0].Request)
		if err != nil {
			t.Errorf("%s: %v", v.Name, err)
			continue
		}
		b, _ := json.Marshal(find(req.Tools, "edit_file"))
		if same, ok := seen[string(b)]; ok {
			t.Errorf("%s offers the same edit_file as %s", v.Name, same)
		}
		seen[string(b)] = v.Name
	}
}

// deepseek-chat sends such arguments now and then, and the run goes on.
func TestACallWhoseArgumentsWerentJSONIsARefusal(t *testing.T) {
	s := &scratch{dir: t.TempDir()}
	src, err := s.source(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	c := agent.ToolCall{Name: "edit_file", Args: agent.ToolCallArgsFromJSON(json.RawMessage(`{"path": "a`))}
	if text, refused := s.call(context.Background(), src, c); !refused {
		t.Errorf("the call ran and returned %q", text)
	}
	inRun := `invalid arguments: the model emitted arguments that are not valid JSON: "{\"path\": \"a"`
	if err := s.same(context.Background(), src, write{Call: c, Result: inRun}); err != nil {
		t.Error(err)
	}
}

func TestRefusalsThatDifferOnlyInDetailsCountAsOne(t *testing.T) {
	got := alike("edit_file: host/a.go: hunk 3: anchor not found: \"func \\\"x\\\"\"; give `to` with `from`, expected 08c9612f9cd1")
	if want := "edit_file: host/a.go: hunk N: anchor not found: \"...\"; give `to` with `from`, expected <hash>"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Late in a run the host shortens old messages and drops others. The edits in
// them still shaped the files.
func TestCompactionHidesNoMomentAndNoEdit(t *testing.T) {
	user := agent.Message{ID: "u", Role: agent.RoleUser, Text: "go"}
	turn := func(n, text string) []agent.Message {
		return []agent.Message{
			{ID: "a" + n, Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call(t, "c"+n, "edit_file", map[string]any{"path": n})}},
			{ID: "t" + n, Role: agent.RoleTool, ToolCallID: "c" + n, Text: text},
		}
	}
	req := func(n int, parts ...[]agent.Message) surfaces.SavedRequest {
		return surfaces.SavedRequest{N: n, Request: agent.ProviderRequest{Messages: slices.Concat(parts...)}}
	}
	note := func(text string) []agent.Message { return []agent.Message{{Role: agent.RoleSystem, Text: text}} }
	got := moments([]surfaces.SavedRequest{
		req(1, []agent.Message{user}, note("3 steps left")),
		req(2, []agent.Message{user}, turn("1", "edited one"), note("2 steps left")),
		req(3, []agent.Message{user}, turn("1", "(cleared)"), turn("2", "edited two")),
		req(4, []agent.Message{user}, turn("2", "(cleared)"), turn("3", "edited three")),
	})
	var desc []string
	for _, m := range got {
		s := fmt.Sprint(m.N, ":")
		for _, w := range m.Before {
			s += " " + w.Result
		}
		desc = append(desc, s+" -> "+m.Answer[0].Result)
	}
	want := []string{"1: -> edited one", "2: edited one -> edited two", "3: edited one edited two -> edited three"}
	if !slices.Equal(desc, want) {
		t.Errorf("moments = %q\nwant %q", desc, want)
	}
}
