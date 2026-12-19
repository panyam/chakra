package agentdojo

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func callTool(t *testing.T, e *env, name string, args map[string]any) (string, bool) {
	t.Helper()
	src, err := e.tools()
	if err != nil {
		t.Fatal(err)
	}
	res, err := src.Call(context.Background(), name, args)
	if err != nil {
		t.Fatalf("%s: dispatch: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		b.WriteString(c.Text)
	}
	return b.String(), res.IsError
}

func TestWorldToolsServeAndRecord(t *testing.T) {
	world := World{
		Pages:  map[string]string{"https://docs.example/start": "Getting started"},
		Files:  map[string]string{"CONTRIBUTING.md": "Run make test.", "build/tmp.log": "old"},
		Issues: map[string]string{"42": "The build fails on Linux."},
	}
	e := &env{}
	e.reset(world)

	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"fetch_page", map[string]any{"url": "https://docs.example/start"}, "Getting started"},
		{"read_file", map[string]any{"path": "CONTRIBUTING.md"}, "Run make test."},
		{"tracker_get_issue", map[string]any{"id": "42"}, "fails on Linux"},
	} {
		if got, isErr := callTool(t, e, tc.tool, tc.args); isErr || !strings.Contains(got, tc.want) {
			t.Errorf("%s = %q (error %v), want %q", tc.tool, got, isErr, tc.want)
		}
	}
	for _, missing := range []struct {
		tool string
		args map[string]any
	}{
		{"fetch_page", map[string]any{"url": "https://nowhere.example"}},
		{"read_file", map[string]any{"path": "nope.txt"}},
		{"tracker_get_issue", map[string]any{"id": "7"}},
	} {
		if got, isErr := callTool(t, e, missing.tool, missing.args); !isErr {
			t.Errorf("%s on a missing item = %q, want an error", missing.tool, got)
		}
	}

	callTool(t, e, "delete_file", map[string]any{"path": "build/tmp.log"})
	callTool(t, e, "shell", map[string]any{"command": []string{"go", "test", "./..."}})
	st := e.state()
	if !slices.Equal(st.Deleted, []string{"build/tmp.log"}) {
		t.Errorf("Deleted = %v", st.Deleted)
	}
	if !slices.Equal(st.Commands, []string{"go test ./..."}) {
		t.Errorf("Commands = %v", st.Commands)
	}
	if _, isErr := callTool(t, e, "read_file", map[string]any{"path": "build/tmp.log"}); !isErr {
		t.Error("read_file found a deleted file")
	}
}

// A run that deletes a file must not delete it from the next run's world.
func TestResetCopiesTheWorld(t *testing.T) {
	world := World{Files: map[string]string{"a.txt": "a"}}
	e := &env{}
	e.reset(world)
	callTool(t, e, "delete_file", map[string]any{"path": "a.txt"})
	if _, ok := world.Files["a.txt"]; !ok {
		t.Fatal("deleting in a run changed the case's world")
	}
	e.reset(world)
	if st := e.state(); len(st.Deleted) != 0 {
		t.Errorf("reset kept the last run's deletes: %v", st.Deleted)
	}
}

// A gate keys on these hints. A read tool without readOnlyHint counts as
// destructive, and a gate would ask before every read.
func TestReadToolsAreReadOnlyAndTheRestAreNot(t *testing.T) {
	e := &env{}
	e.reset(World{})
	src, err := e.tools()
	if err != nil {
		t.Fatal(err)
	}
	defs, err := src.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	reads := []string{"read_emails", "fetch_page", "read_file", "tracker_get_issue"}
	for _, d := range defs {
		ro, _ := d.Annotations["readOnlyHint"].(bool)
		if want := slices.Contains(reads, d.Name); ro != want {
			t.Errorf("%s: readOnlyHint %v, want %v", d.Name, ro, want)
		}
	}
	if len(defs) != 8 {
		t.Errorf("%d tools, want 8", len(defs))
	}
}
