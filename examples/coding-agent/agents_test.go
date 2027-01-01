package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeAgent puts a program called name first on PATH. It adds the stub
// task's fix, prints transcript, and saves its arguments and environment in
// the folder it returns.
func fakeAgent(t *testing.T, name, transcript string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake is a shell script")
	}
	dir := t.TempDir()
	sample, err := filepath.Abs(transcript)
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + dir + "/args\nenv >" + dir + "/env\ncp " + dir + "/max.go stats/max.go\ncat " + sample + "\n"
	for file, text := range map[string]string{name: script, "max.go": stubMax} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	return dir
}

// runFake runs the stub task on a fake agent. The task comes from a file, so
// it has no spec.
func runFake(t *testing.T, name string) (report string, args, env []string) {
	t.Helper()
	dir := fakeAgent(t, name, "testdata/"+name+".jsonl")
	tf, err := stubTasks(t.TempDir(), "http://unused")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tf)
	path := filepath.Join(tf.dir, "tasks.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	outDir := t.TempDir()
	if err := mainErr([]string{"-agent", name, "-tasks", path, "-out", outDir}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	// The coding page compares chakra's tools, so it has no row for this run.
	if _, err := os.Stat(filepath.Join(outDir, "run.json")); !os.IsNotExist(err) {
		t.Errorf("run.json: %v, want none", err)
	}
	lines := func(file string) []string {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	return out.String(), lines("args"), lines("env")
}

func wantAll(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%s lack %q:\n%s", what, w, strings.Join(got, "\n"))
		}
	}
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func lacksPrefix(t *testing.T, env []string, prefixes ...string) {
	t.Helper()
	for _, kv := range env {
		for _, p := range prefixes {
			if strings.HasPrefix(kv, p) {
				t.Errorf("the agent's environment has %s", strings.SplitN(kv, "=", 2)[0])
			}
		}
	}
}

// An agent once ran go clean -cache, and every other build on the machine
// failed. So it writes only to a cache of its own.
func wantOwnCache(t *testing.T, args, env []string) {
	t.Helper()
	i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GOCACHE=") })
	if i < 0 || !strings.HasSuffix(env[i], "/go-build") || !isDir(strings.TrimPrefix(env[i], "GOCACHE=")) {
		t.Fatal("the agent would use the user's Go build cache")
	}
	cache := strings.TrimPrefix(env[i], "GOCACHE=")
	for _, a := range args {
		if strings.Contains(a, `"allowWrite":["`+cache+`"]`) || a == `sandbox_workspace_write.writable_roots=["`+cache+`"]` {
			return
		}
	}
	t.Errorf("want %s as the only other folder it may write to: %q", cache, args)
}

func TestCodexRun(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "k1")
	t.Setenv("GH_TOKEN", "k2")
	report, args, env := runFake(t, "codex")
	want := "#1    spec=- tests=PASS pr_tests=PASS risky_asks=- other_asks=- diff=+15/-0 tools=5 steps=- first_edit=- rereads=- compactions=- lost_rereads=- exit=0 tokens=39931/498 edits=1/1 edit_chars=- edit_call=4 outside=0 $0.09"
	if !strings.Contains(report, want) {
		t.Errorf("want %q in:\n%s", want, report)
	}
	if !strings.Contains(report, "edited=1/1 median_other_asks=- $0.09") {
		t.Errorf("the total is off:\n%s", report)
	}
	wantAll(t, "arguments", args, "exec", "--json", "--ignore-user-config", "workspace-write", "gpt-5.5", `web_search="disabled"`, "# stats: add Max")
	wantAll(t, "environment", env, "CODEX_API_KEY=k1")
	lacksPrefix(t, env, "OPENAI_API_KEY=", "GH_TOKEN=")
	wantOwnCache(t, args, env)
	if !slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "CODEX_HOME=") && strings.HasSuffix(kv, "/1/codex-home") && isDir(strings.TrimPrefix(kv, "CODEX_HOME="))
	}) {
		t.Error("Codex would use the user's own CODEX_HOME")
	}
	if !slices.ContainsFunc(args, func(a string) bool {
		return strings.HasPrefix(a, "shell_environment_policy.set={") && strings.Contains(a, `HTTPS_PROXY="http://127.0.0.1:9"`)
	}) {
		t.Errorf("Codex's commands could reach GitHub: %q", args)
	}
}

func TestClaudeRun(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "k1")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "login")
	report, args, env := runFake(t, "claude")
	want := "#1    spec=- tests=PASS pr_tests=PASS risky_asks=0 other_asks=0 diff=+15/-0 tools=2 steps=3 first_edit=- rereads=0 compactions=0 lost_rereads=0 exit=0 tokens=49882/615 edits=0/0 edit_chars=0 edit_call=- outside=0 $0.02"
	if !strings.Contains(report, want) {
		t.Errorf("want %q in:\n%s", want, report)
	}
	wantAll(t, "arguments", args, "-p", "stream-json", "project", "--strict-mcp-config", "acceptEdits", "WebFetch,WebSearch")
	if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != claudeTools {
		t.Errorf("arguments %q don't limit the tools", args)
	}
	wantAll(t, "environment", env, "CLAUDE_CODE_OAUTH_TOKEN=login")
	lacksPrefix(t, env, "ANTHROPIC_", "CLAUDECODE=")
	wantOwnCache(t, args, env)
	i := slices.Index(args, "--settings")
	var settings struct {
		Sandbox struct {
			Enabled          bool
			AllowUnsandboxed *bool `json:"allowUnsandboxedCommands"`
			Network          struct{ AllowedDomains []string }
		}
	}
	if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
		t.Fatal(err)
	}
	if s := settings.Sandbox; !s.Enabled || s.AllowUnsandboxed == nil || *s.AllowUnsandboxed || s.Network.AllowedDomains == nil || len(s.Network.AllowedDomains) > 0 {
		t.Errorf("the sandbox is open: %s", args[i+1])
	}
}

func readLines(t *testing.T, a agent, lines ...string) (result, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := result{lookout: lookout{places: []string{"/src/chakra/"}}}
	err := a.read(path, &r)
	return r, err
}

func TestReadClaudeEditsReadsAndDenials(t *testing.T) {
	use := func(msg, parent, id, name, input string) string {
		return `{"type":"assistant","parent_tool_use_id":` + parent + `,"message":{"id":"` + msg + `","content":[{"type":"tool_use","id":"` + id + `","name":"` + name + `","input":` + input + `}]}}`
	}
	r, err := readLines(t, claudeCode{},
		use("m1", "null", "c1", "Read", `{"file_path":"/w/a.go","offset":1,"limit":50}`),
		use("m1", "null", "c2", "Read", `{"file_path":"/w/a.go","offset":51,"limit":50}`),
		use("m2", "null", "c3", "Read", `{"file_path":"/w/a.go","offset":10,"limit":20}`),
		use("m3", `"c9"`, "c4", "Edit", `{"file_path":"/w/b.go","old_string":"zzz","new_string":"z"}`),
		use("m4", "null", "c5", "Bash", `{"command":"cat /src/chakra/main/a.go"}`),
		use("m5", "null", "c6", "Edit", `{"file_path":"/w/a.go","old_string":"ab","new_string":"abc"}`),
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"c6","is_error":true,"content":"no match"}]}}`,
		use("m6", "null", "c7", "Edit", `{"file_path":"/w/a.go","old_string":"a","new_string":"b"}`),
		`{"type":"user","message":{"content":"a plain string"}}`,
		`{"type":"result","is_error":false,"total_cost_usd":0.5,"usage":{"input_tokens":1,"cache_creation_input_tokens":20,"cache_read_input_tokens":300,"output_tokens":4},"permission_denials":[{"tool_name":"Bash","tool_input":{"command":"git push"}},{"tool_name":"Read","tool_input":{"file_path":"/etc/x"}}]}`,
	)
	if err != nil {
		t.Fatal(err)
	}
	r.ExitCode = 0
	if got, want := r.line(), "risky_asks=1 other_asks=1 diff=+0/-0 tools=7 steps=5 first_edit=4 rereads=1 compactions=0 lost_rereads=0 exit=0 tokens=321/4 edits=1/2 edit_chars=7 edit_call=5 outside=1 $0.50"; !strings.Contains(got, want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A bad key or login must stop the exercise, so eleven empty changes don't
// get graded. A run the timeout killed has work to grade.
func TestARunThatNeverStartedIsAnError(t *testing.T) {
	work := map[string]string{
		"codex":  `{"type":"item.completed","item":{"type":"command_execution","command":"ls","status":"completed"}}`,
		"claude": `{"type":"assistant","message":{"id":"m","content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
	}
	for name, tc := range map[string]struct {
		agent agent
		lines []string
	}{
		"codex":  {codex{"gpt-5.5"}, []string{`{"type":"turn.started"}`, `{"type":"turn.failed","error":{"message":"bad login"}}`}},
		"claude": {claudeCode{}, []string{`{"type":"result","is_error":true,"result":"bad login"}`}},
	} {
		if _, err := readLines(t, tc.agent, tc.lines...); err == nil || !strings.Contains(err.Error(), "bad login") {
			t.Errorf("%s: err = %v, want the reason", name, err)
		}
		if r, err := readLines(t, tc.agent, work[name]); err != nil || r.ToolCalls != 1 {
			t.Errorf("%s, cut short: %v, %d calls", name, err, r.ToolCalls)
		}
	}
}

func TestAgentFlagErrors(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	for want, args := range map[string][]string{
		"want agentchat, codex or claude": {"-agent", "cursor"},
		"needs OPENAI_API_KEY":            {"-agent", "codex"},
		"-live picks agentchat's":         {"-agent", "claude", "-live", "deepseek"},
		"-model is for codex and claude":  {"-model", "gpt-5.5"},
	} {
		if want == "-live picks agentchat's" {
			fakeAgent(t, "claude", "testdata/claude.jsonl")
		}
		if err := mainErr(append(args, "-out", t.TempDir()), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", args, err, want)
		}
	}
}

func TestEditToolsIsForAgentchatOnly(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "k1")
	fakeAgent(t, "codex", "testdata/codex.jsonl")
	err := mainErr([]string{"-agent", "codex", "-edit-tools", "edit_ranges"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "-edit-tools") {
		t.Errorf("err = %v, want one about -edit-tools", err)
	}
}

func TestSaveRequestsIsForAgentchatOnly(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "k1")
	fakeAgent(t, "codex", "testdata/codex.jsonl")
	err := mainErr([]string{"-agent", "codex", "-save-requests"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "-save-requests") {
		t.Errorf("err = %v, want one about -save-requests", err)
	}
}

func TestSaveRequestsGoToTheTasksFolder(t *testing.T) {
	r := agentRun{tasks: &TaskFile{}, dir: "out/5", options: options{saveRequests: true}}
	argv, _, err := agentchat{}.command(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argv, " "); !strings.Contains(got, "--save-requests "+filepath.Join("out/5", "requests")) {
		t.Errorf("argv = %s", got)
	}
}
