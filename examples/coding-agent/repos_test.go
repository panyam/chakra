package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// taskFile writes a task file with one task for each issue, and loads it.
func taskFile(t *testing.T, name, tasks string) *TaskFile {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(p, []byte(`{"name": "`+name+`", "repo": ".", "tasks": [`+tasks+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tf, err := loadTasks(p)
	if err != nil {
		t.Fatal(err)
	}
	return tf
}

// Two repos can both have an issue 561, and each gets its own spec, folder
// and name in the report.
func TestTasksOfTwoReposDoNotMix(t *testing.T) {
	const task = `{"issue": 561, "base": "a", "fix": "b", "test": ["true"]}`
	for _, tc := range []struct {
		name, id, label string
		spec            *Spec
	}{
		{"", "561", "#561", &spec561},
		{"elsewhere", "elsewhere-561", "elsewhere-561", nil},
	} {
		got := taskFile(t, tc.name, task).Tasks[0]
		if got.spec() != tc.spec {
			t.Errorf("%q: the wrong spec, or none", tc.name)
		}
		if got.id() != tc.id || got.label() != tc.label {
			t.Errorf("%q: id %s and label %s, want %s and %s", tc.name, got.id(), got.label(), tc.id, tc.label)
		}
		if line := (result{Repo: got.repo, Issue: got.Issue}).line(); !strings.HasPrefix(line, tc.label+" ") {
			t.Errorf("%q: report line %q", tc.name, line)
		}
	}
}
