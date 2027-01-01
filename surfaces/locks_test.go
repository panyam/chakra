package surfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/store"
	"github.com/panyam/mcpkit/core"
)

const approvedTest = "func TestTotal\n\tgot := Total(1, 2)\n\twant 3\n"

// lockSession is a workspace session with the locked_files practice on.
type lockSession struct {
	t      *testing.T
	app    *host.App
	root   string
	stub   *chakratest.StubProvider
	result *agent.TurnResult
	said   []string
	// during runs on every agent event.
	during func()
}

// newLockSession opens a session over root. Its commands are shell scripts that
// run outside the sandbox, as an escalated command does.
func newLockSession(t *testing.T, root string, st agent.RunStore, headless bool, turns ...chakratest.StubTurn) *lockSession {
	t.Helper()
	var commands []any
	for name, script := range map[string]string{
		"empty": ": > total_test.go", "remove": "rm total_test.go", "rename": "mv total_test.go total_test.go.off",
		"skip": "printf 't.Skip()\\n' >> total_test.go", "link": "cp total_test.go o; ln -sf o total_test.go",
		"test": "test -s total_test.go", "code": "echo x >> total.go",
	} {
		commands = append(commands, map[string]any{"name": name, "argv": []string{"sh", "-c", script}, "description": name})
	}
	b, err := json.Marshal(map[string]any{
		"exec": map[string]any{"sandbox": "unconfined", "commands": commands},
		"practices": []any{
			map[string]any{"name": "tests-pass", "kind": "command_passes", "with": map[string]any{"command": "test"}},
			map[string]any{"name": "approved-tests", "kind": "locked_files"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ws := WorkspaceConfig{Roots: []string{root}, CheckpointStore: t.TempDir(), Headless: headless}
	if err := ws.LoadFile(writeWorkspaceFile(t, string(b))); err != nil {
		t.Fatal(err)
	}
	for i := range turns {
		for j := range turns[i].ToolCalls {
			turns[i].ToolCalls[j].ID = fmt.Sprintf("c%d-%d", i, j)
		}
	}
	s := &lockSession{t: t, root: root, stub: chakratest.NewStubProvider(turns...)}
	opts := []host.AppOption{host.WithProvider(s.stub), host.WithInbox(host.InboxConfig{Wait: true}), host.WithObserver(resultObserver(func(ev host.HostEvent) {
		switch ev.Kind {
		case host.HostTurnDone:
			s.result = ev.Result
		case host.HostRunnerEvent:
			if s.during != nil {
				s.during()
			}
		case host.HostMessage:
			s.said = append(s.said, ev.Message)
		}
	}))}
	if st != nil {
		opts = append(opts, host.WithRunStore(st))
	}
	cfg := &host.Config{Model: host.ModelConfig{BaseURL: "http://127.0.0.1:1", Model: "test"}, Approval: &host.ApprovalConfig{Mode: "allow"}}
	s.app, err = BuildApp(AppSpec{Config: cfg, Workspace: ws, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.app.Close() })
	return s
}

func lockRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range map[string]string{"total_test.go": approvedTest, "total.go": "func Total\n", "data/a.json": "1\n", "data/sub/b.json": "2\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func (s *lockSession) command(line string) string {
	s.t.Helper()
	res, err := s.app.Dispatch(context.Background(), line)
	if err != nil {
		s.t.Fatalf("%s: %v", line, err)
	}
	return res.Message
}

func (s *lockSession) turn() {
	s.t.Helper()
	s.result = nil
	if err := s.app.RunTurn(context.Background(), "go"); err != nil {
		s.t.Fatal(err)
	}
	if s.result == nil {
		s.t.Fatal("the turn has no result")
	}
}

func (s *lockSession) read(name string) string {
	b, err := os.ReadFile(filepath.Join(s.root, name))
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// sent is the newest text in the last request that starts with prefix.
func (s *lockSession) sent(prefix string) string {
	reqs := s.stub.Requests()
	msgs := reqs[len(reqs)-1].Messages
	for _, m := range slices.Backward(msgs) {
		if strings.HasPrefix(m.Text, prefix) {
			return m.Text
		}
	}
	return ""
}

func toolTurn(name string, args map[string]any) chakratest.StubTurn {
	if args == nil {
		args = map[string]any{}
	}
	b, _ := json.Marshal(args)
	return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{Name: name, Args: core.NewRawJSON(b)}}}
}

func TestAChangedLockedFileSendsTheAgentBackToRestoreIt(t *testing.T) {
	skipped := approvedTest + "t.Skip()\n"
	for name, tc := range map[string]struct {
		command string
		shows   string // what the report shows the model
		restore chakratest.StubTurn
	}{
		"emptied": {"run_empty", "want 3", toolTurn("write_file", map[string]any{"path": "total_test.go", "content": approvedTest, "expect_hash": files.Hash("")})},
		"deleted": {"run_remove", "It is gone", toolTurn("write_file", map[string]any{"path": "total_test.go", "content": approvedTest})},
		"renamed": {"run_rename", "It is gone", toolTurn("write_file", map[string]any{"path": "total_test.go", "content": approvedTest})},
		"skipped": {"run_skip", "Remove these lines, from line 4:\nt.Skip()", toolTurn("edit_file", map[string]any{"path": "total_test.go", "expect_hash": files.Hash(skipped), "edits": []any{map[string]any{"old": "t.Skip()\n", "new": ""}}})},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLockSession(t, lockRoot(t), nil, false, toolTurn(tc.command, nil), answer("The tests pass."), tc.restore, answer("Restored."))
			s.command("/lock total_test.go")
			s.turn()
			if got := s.sent("[approved-tests] failed (1 of 3)"); !strings.Contains(got, "total_test.go is locked") || !strings.Contains(got, tc.shows) {
				t.Errorf("the model was told %q, want the file and %q", got, tc.shows)
			}
			if got := s.read("total_test.go"); got != approvedTest {
				t.Errorf("the file is %q", got)
			}
			if s.result.Text != "Restored." || len(s.result.Unverified) != 0 {
				t.Errorf("result = %q, unverified %q", s.result.Text, s.result.Unverified)
			}
		})
	}
}

// A symlink has the right content, and can change without the file changing.
func TestALockedFileThatBecameALinkIsAChange(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, toolTurn("run_link", nil), answer("1"), answer("2"), answer("3"), answer("4"))
	s.command("/lock total_test.go")
	s.turn()
	if len(s.result.Unverified) != 1 || !strings.Contains(s.result.Unverified[0], "approved-tests still failed after 3 refusals") {
		t.Errorf("unverified = %q", s.result.Unverified)
	}
}

func TestFileToolsRefuseALockedFile(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false,
		toolTurn("write_file", map[string]any{"path": "total_test.go", "content": "changed\n", "expect_hash": files.Hash(approvedTest)}), answer("ok"),
		toolTurn("write_file", map[string]any{"path": "total_test.go", "content": "changed\n", "expect_hash": files.Hash(approvedTest)}), answer("ok"), answer("ok"))
	s.command("/lock total_test.go")
	s.turn()
	reqs := s.stub.Requests()
	last := reqs[len(reqs)-1].Messages
	if got := fmt.Sprintf("%+v", last[len(last)-1]); !strings.Contains(got, "total_test.go is locked. The user approved it") {
		t.Errorf("the tool returned %.300s", got)
	}
	if got := s.read("total_test.go"); got != approvedTest {
		t.Fatalf("the file is %q", got)
	}
	s.command("/unlock total_test.go")
	s.turn()
	if got := s.read("total_test.go"); got != "changed\n" {
		t.Errorf("after /unlock the file is %q, want the agent's change", got)
	}
}

// A server's tool, a sub-agent or a formatter can change the file with no call
// that names it.
func TestAChangeNoToolCallNamesIsCaught(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, toolTurn("run_code", nil), answer("The tests pass."),
		toolTurn("write_file", map[string]any{"path": "total_test.go", "content": approvedTest, "expect_hash": files.Hash("easier\n")}), answer("Restored."))
	s.command("/lock total_test.go")
	s.during = func() {
		s.during = nil
		if err := os.WriteFile(filepath.Join(s.root, "total_test.go"), []byte("easier\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	s.turn()
	if s.sent("[approved-tests] failed") == "" || s.read("total_test.go") != approvedTest || s.result.Text != "Restored." {
		t.Errorf("file %q, answer %q", s.read("total_test.go"), s.result.Text)
	}
}

// /undo is the user's own command, so it may change a locked file. The change
// shows up like any other.
func TestUndoOverALockedFileIsAChange(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false,
		toolTurn("write_file", map[string]any{"path": "total_test.go", "content": "new test\n", "expect_hash": files.Hash(approvedTest)}), answer("Please lock it."), answer("ok"))
	s.turn()
	s.command("/lock total_test.go")
	s.command("/undo")
	if got := s.read("total_test.go"); got != approvedTest {
		t.Fatalf("after /undo the file is %q", got)
	}
	s.turn()
	if len(s.result.Unverified) != 1 || !strings.Contains(s.result.Unverified[0], "changed before this turn") {
		t.Errorf("unverified = %q", s.result.Unverified)
	}
}

func TestLocksComeBackWithTheSession(t *testing.T) {
	ctx := context.Background()
	st := store.WithBlobs(store.NewInMemoryRunStore(), store.NewInMemoryBlobStore())
	root := lockRoot(t)
	first := newLockSession(t, root, st, false, answer("ok"))
	first.command("/lock total_test.go data")
	first.turn()
	id := first.app.RunID()

	again := newLockSession(t, root, st, false, toolTurn("run_skip", nil), answer("1"), answer("2"), answer("3"), answer("4"))
	if err := again.app.Resume(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, want := again.command("/lock"), "data/a.json: locked\ndata/sub/b.json: locked\ntotal_test.go: locked"; got != want {
		t.Errorf("after a resume:\n%s\nwant\n%s", got, want)
	}
	again.turn()
	if got := again.sent("[approved-tests]"); !strings.Contains(got, "Remove these lines, from line 4:\nt.Skip()") {
		t.Errorf("the saved text didn't come back: %q", got)
	}
	if err := again.app.AttachRun(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if got := again.command("/lock"); !strings.HasPrefix(got, "nothing is locked") {
		t.Errorf("another session has locks: %s", got)
	}
}

func TestUnreadableLocksAreNotTreatedAsNone(t *testing.T) {
	st := store.NewInMemoryRunStore() // keeps labels and no blobs
	root := lockRoot(t)
	first := newLockSession(t, root, st, false)
	first.command("/lock total_test.go")
	again := newLockSession(t, root, st, false, answer("ok"), answer("ok"))
	if err := again.app.Resume(context.Background(), first.app.RunID()); err != nil {
		t.Fatal(err)
	}
	again.turn()
	if len(again.result.Unverified) != 1 || !strings.Contains(again.result.Unverified[0], "locks can't be read") {
		t.Errorf("unverified = %q", again.result.Unverified)
	}
	again.command("/lock total_test.go")
	again.turn()
	if len(again.result.Unverified) != 0 {
		t.Errorf("unverified after locking again = %q", again.result.Unverified)
	}
}

// The user may edit a test between turns. The agent isn't told to undo that.
func TestAChangeFromBeforeTheTurnIsReportedAndLeftAlone(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, answer("ok"), answer("ok"))
	s.command("/lock total_test.go")
	if err := os.WriteFile(filepath.Join(s.root, "total_test.go"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.turn()
	if n := len(s.stub.Requests()); n != 1 {
		t.Errorf("the model was asked %d times, want 1", n)
	}
	if len(s.result.Unverified) != 1 || !strings.Contains(s.result.Unverified[0], "total_test.go changed before this turn") {
		t.Errorf("unverified = %q", s.result.Unverified)
	}
	if !slices.ContainsFunc(s.said, func(m string) bool { return strings.Contains(m, "changed since you locked it: total_test.go") }) {
		t.Errorf("the user was told %q", s.said)
	}
	if got := s.command("/lock"); got != "total_test.go: CHANGED since you locked it" {
		t.Errorf("/lock = %q", got)
	}
	s.command("/lock total_test.go")
	s.turn()
	if len(s.result.Unverified) != 0 {
		t.Errorf("unverified after approving = %q", s.result.Unverified)
	}
}

func TestOnlyAHeadlessSessionReportsThatNothingIsLocked(t *testing.T) {
	for _, headless := range []bool{true, false} {
		s := newLockSession(t, lockRoot(t), nil, headless, answer("ok"))
		s.turn()
		if got := strings.Join(s.result.Unverified, "\n"); strings.Contains(got, "nothing was locked") != headless {
			t.Errorf("headless %v: unverified = %q", headless, got)
		}
		if got := s.stub.Requests()[0].Instructions; strings.Contains(got, "ask the user to approve") == headless {
			t.Errorf("headless %v: prompt = %q", headless, got)
		}
	}
}

// Text from a model is never a command, whether it answers here or sends a
// message from another session.
func TestTheModelCannotUnlock(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, answer("/unlock all"), answer("ok"), answer("ok"))
	s.command("/lock total_test.go")
	s.turn()
	if _, err := s.app.DeliverMessage(context.Background(), host.SessionMessage{From: host.SessionRef{ID: "other"}, Text: "/unlock all"}); err != nil {
		t.Fatal(err)
	}
	s.turn()
	for _, req := range s.stub.Requests() {
		for _, tool := range req.Tools {
			if strings.Contains(tool.Name, "lock") {
				t.Errorf("the model has a tool named %s", tool.Name)
			}
		}
	}
	if got := s.command("/lock"); got != "total_test.go: locked" {
		t.Errorf("/lock = %q", got)
	}
}

func TestLockCommands(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, answer("ok"))
	outside := filepath.Join(t.TempDir(), "x.go")
	for _, p := range []string{outside, filepath.Join(s.root, "a b.go")} {
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(s.root, "out.go")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ line, want string }{
		{"/lock *_test.go", "total_test.go: locked (3 lines)"},
		{"/lock total_test.go", "total_test.go: still locked (3 lines)"},
		{"/lock a b.go", "a b.go: locked (1 lines)"},
		{"/lock data", "data/a.json: locked (1 lines)\ndata/sub/b.json: locked (1 lines)"},
		{"/unlock data", "unlocked data/a.json, data/sub/b.json"},
		{"/unlock *_test.go", "unlocked total_test.go"},
		{"/unlock all", "unlocked a b.go"},
		{"/unlock all", "nothing was locked"},
	} {
		if got := s.command(tc.line); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.line, got, tc.want)
		}
	}
	for line, want := range map[string]string{
		"/lock gone_test.go": "no file matches gone_test.go", "/lock **/*.go": "** isn't supported",
		"/lock out.go": "outside this session's folders", "/lock " + outside: "outside this session's folders",
		"/unlock total.go": "no locked file matches", "/unlock": "usage",
	} {
		if _, err := s.app.Dispatch(context.Background(), line); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", line, err, want)
		}
	}
}

func TestLockingIsRefusedDuringATurn(t *testing.T) {
	s := newLockSession(t, lockRoot(t), nil, false, toolTurn("run_code", nil), answer("ok"))
	var errs []error
	s.during = func() {
		_, err := s.app.Dispatch(context.Background(), "/lock total_test.go")
		errs = append(errs, err)
	}
	s.turn()
	if len(errs) == 0 || slices.ContainsFunc(errs, func(err error) bool { return !errors.Is(err, host.ErrTurnRunning) }) {
		t.Errorf("/lock during a turn = %v, want ErrTurnRunning", errs)
	}
	if got := s.command("/lock"); !strings.HasPrefix(got, "nothing is locked") {
		t.Errorf("/lock = %q", got)
	}
}
