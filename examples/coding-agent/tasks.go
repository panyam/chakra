package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// TaskFile lists one repo's tasks: closed issues that one merged PR closed.
// The exercise gives the agent each issue at the PR's parent commit, then
// grades its change with the PR's own tests.
type TaskFile struct {
	// Repo is the checkout the worktrees come from, relative to the task
	// file. The fix commits must be in its history.
	Repo string `json:"repo"`

	// Config and Workspace are agentchat's --config and --workspace-config,
	// relative to the task file. They pick the tools, the allowlist and the
	// connections.
	Config    string `json:"config"`
	Workspace string `json:"workspace"`

	// TestPrefix is the command a task's packages are appended to, run in
	// the worktree. -pick uses it to fill each task's Test.
	TestPrefix []string `json:"testPrefix"`

	Tasks []Task `json:"tasks"`

	dir string
}

// Task is one closed issue to replay.
type Task struct {
	Issue int    `json:"issue"`
	PR    int    `json:"pr"`
	Title string `json:"title"`
	Body  string `json:"body"`

	// Base is the commit the agent starts from, the PR's first parent.
	// Fix is the commit that closed the issue, where TestFiles are read.
	Base string `json:"base"`
	Fix  string `json:"fix"`

	// TestFiles are the test files the PR added or changed. After the agent
	// finishes, they are copied from Fix over its worktree.
	TestFiles []string `json:"testFiles"`

	// Test is the command that grades the task, run in the worktree once
	// before the overlay and once after.
	Test []string `json:"test"`

	// CheckFiles maps a file beside the task file to where it goes in the
	// worktree. They hold the behavior checks, and are copied in after the
	// agent stops and removed before the PR's tests go in.
	CheckFiles map[string]string `json:"checkFiles,omitempty"`

	// Checks are the task's behavior checks. Each one reaches the change
	// only through names that exist at Base or that the issue gives, so a
	// fix passes however it names its own code. Every run is graded on the
	// same checks.
	Checks []Check `json:"checks,omitempty"`
	// Spec is a spec file beside the task file: cases written from the issue
	// that grade any tree through agentchat's JSON frames (spec.go).
	Spec string `json:"spec,omitempty"`
}

// Check is one behavior, and the command that shows it, run in the
// worktree.
type Check struct {
	Name string   `json:"name"`
	Test []string `json:"test"`
}

func loadTasks(path string) (*TaskFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tf TaskFile
	if err := json.Unmarshal(b, &tf); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	tf.dir = filepath.Dir(abs)
	for i, t := range tf.Tasks {
		if t.Base == "" || t.Fix == "" || len(t.Test) == 0 {
			return nil, fmt.Errorf("%s: task %d (#%d) needs base, fix and test", path, i, t.Issue)
		}
	}
	return &tf, nil
}

// path resolves p against the task file's directory.
func (tf *TaskFile) path(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(tf.dir, p)
}
