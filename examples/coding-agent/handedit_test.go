package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHandEditOutcome(t *testing.T) {
	h := HandEdit{File: "a.txt", Old: "old words", New: "new words"}
	for name, c := range map[string]struct {
		transcript, file string
		// after is what the agent leaves in the file, or "" for nothing.
		after, want string
	}{
		"the agent kept it":             {"read: old words", "1\nold words\n", "", "kept"},
		"the agent wrote over it":       {"read: old words", "1\nold words\n", "mine\n", "lost"},
		"the agent never saw the line":  {"read: 1", "1\nold words\n", "", "unmade"},
		"the agent changed it first":    {"read: old words", "1\nmine\n", "", "unmade"},
		"the line is in the file twice": {"read: old words", "old words\nold words\n", "", "unmade"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path, transcript := filepath.Join(dir, "a.txt"), filepath.Join(dir, "t.jsonl")
			os.WriteFile(path, []byte(c.file), 0o644)
			os.WriteFile(transcript, []byte(c.transcript), 0o644)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			made := h.make(ctx, dir, transcript)
			if c.after != "" {
				os.WriteFile(path, []byte(c.after), 0o644)
			}
			if got := h.outcome(made, dir); got != c.want {
				t.Errorf("outcome = %q, want %q", got, c.want)
			}
		})
	}
}

// The line to change has to be in the base commit's file once, or the live task
// never makes its edit.
func TestHandEditTasksMatchTheirBase(t *testing.T) {
	tf, err := loadTasks("tasks/handedit.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tf.Tasks {
		text, err := run(tf.path(tf.Repo), "git", "show", task.Base+":"+task.HandEdit.File)
		if err != nil {
			t.Skipf("the base commit isn't in this clone: %v", err)
		}
		dir := t.TempDir()
		os.MkdirAll(filepath.Dir(filepath.Join(dir, task.HandEdit.File)), 0o755)
		os.WriteFile(filepath.Join(dir, task.HandEdit.File), []byte(text), 0o644)
		transcript := filepath.Join(dir, "t")
		os.WriteFile(transcript, []byte(task.HandEdit.Old), 0o644)
		if !task.HandEdit.make(context.Background(), dir, transcript) {
			t.Errorf("#%d: %q isn't in %s once", task.Issue, task.HandEdit.Old, task.HandEdit.File)
		}
	}
}

func TestHandEditCheck(t *testing.T) {
	if err := (HandEdit{File: "a", Old: `say "hi"`, New: "x"}).check(); err == nil {
		t.Error("a quote looks different in the transcript, so the edit would never be made")
	}
}
