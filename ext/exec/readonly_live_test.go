//go:build exec_live && (darwin || linux)

package exec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveACommandCannotChangeAReadOnlyFile(t *testing.T) {
	root := workspace(t)
	kept := filepath.Join(root, "pkg", "kept_test.go")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := NewSource(Config{Roots: []string{root}, Shell: &ShellConfig{}, ReadOnly: func() []string { return []string{kept} }})
	if err != nil {
		t.Fatal(err)
	}
	run := func(script string) string {
		res, err := s.Call(context.Background(), ShellTool, map[string]any{"command": []any{"sh", "-c", script}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].Text
	}
	for _, script := range []string{
		"echo x > pkg/kept_test.go",
		"rm pkg/kept_test.go",
		"mv pkg/kept_test.go pkg/other",
		"mv pkg pkg2",
		"rm -rf pkg",
		"echo x > y && mv y pkg/kept_test.go",
	} {
		if out := run(script); strings.Contains(out, " exited 0 ") {
			t.Errorf("%s was allowed: %s", script, out)
		}
		if b, err := os.ReadFile(kept); err != nil || string(b) != "kept\n" {
			t.Fatalf("after %s the file is %q, %v", script, b, err)
		}
	}
	if out := run("cat pkg/kept_test.go && echo x > pkg/new.go && mv pkg/new.go pkg/newer.go"); !strings.Contains(out, " exited 0 ") {
		t.Errorf("ordinary work beside the file failed: %s", out)
	}
}
