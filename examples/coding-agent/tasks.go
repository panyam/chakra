package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// TaskFile lists one repo's tasks: closed issues that one merged PR closed.
// The exercise gives the agent each issue at the PR's parent commit, then
// grades its change against the issue's spec.
type TaskFile struct {
	// Name is the repo's short name, such as devloop. It goes in front of the
	// issue number in folder names, the report and run.json, since two repos
	// can both have an issue 57. chakra's own task files leave it out.
	Name string `json:"name,omitempty"`

	// Repo is the checkout the worktrees come from, relative to the task
	// file. The fix commits must be in its history.
	Repo string `json:"repo"`

	// Clone is the repo's address. Without a checkout at Repo, the error
	// gives the git clone command. The exercise never clones by itself.
	Clone string `json:"clone,omitempty"`

	// Setup is a command each checkout needs before its tests run, such as an
	// install of its packages. It runs in the agent's tree before the agent
	// starts, and in every tree a spec grades.
	Setup []string `json:"setup,omitempty"`

	// Config and Workspace are agentchat's --config and --workspace-config,
	// relative to the task file. They pick the tools, the allowlist and the
	// connections.
	Config    string `json:"config"`
	Workspace string `json:"workspace"`

	// TestPrefix is the command a task's packages are appended to, run in
	// the worktree. -pick uses it to fill each task's Test.
	TestPrefix []string `json:"testPrefix"`

	// TestMatch is a regular expression for the paths of the repo's test
	// files, which -pick looks for. Empty means Go's.
	TestMatch string `json:"testMatch,omitempty"`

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

	// HandEdit, when set, is a change somebody makes to a file mid-run.
	HandEdit *HandEdit `json:"handEdit,omitempty"`

	// repo is the task file's Name.
	repo string

	// ownSpec is the stub task's spec. Every other task's is in specs.
	ownSpec *Spec
}

// spec is the task's spec, or nil when it has none.
func (t Task) spec() *Spec {
	if t.ownSpec != nil {
		return t.ownSpec
	}
	return specs[t.repo][t.Issue]
}

// id is the issue number, after the repo's name when the task file has one:
// 661, or devloop-57. It is the task's folder under -out and its name in
// run.json.
func (t Task) id() string { return taskID(t.repo, t.Issue) }

// label is the id in the report. An issue of this repo prints as #661.
func (t Task) label() string { return taskLabel(t.repo, t.Issue) }

func taskID(repo string, issue int) string {
	if repo == "" {
		return strconv.Itoa(issue)
	}
	return fmt.Sprintf("%s-%d", repo, issue)
}

func taskLabel(repo string, issue int) string {
	if repo == "" {
		return fmt.Sprintf("#%d", issue)
	}
	return taskID(repo, issue)
}

// specs maps a repo, by its task file's Name, and an issue to the issue's spec.
// chakra's are under "".
var specs = map[string]map[int]*Spec{
	"":          {498: &spec498, 506: &spec506, 531: &spec531, 544: &spec544, 545: &spec545, 546: &spec546, 560: &spec560, 561: &spec561, 652: &spec652, 661: &spec661},
	"devloop":   {49: &specDevloop49, 57: &specDevloop57},
	"notations": {69: &specNotations69, 121: &specNotations121},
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
		tf.Tasks[i].repo = tf.Name
		if t.Base == "" || t.Fix == "" || len(t.Test) == 0 {
			return nil, fmt.Errorf("%s: task %d (#%d) needs base, fix and test", path, i, t.Issue)
		}
		if t.HandEdit != nil {
			if err := t.HandEdit.check(); err != nil {
				return nil, fmt.Errorf("%s: task %d (#%d): %w", path, i, t.Issue, err)
			}
		}
	}
	return &tf, nil
}

// setup runs the Setup command in dir, a checkout of the repo.
func (tf *TaskFile) setup(dir string) error {
	if len(tf.Setup) == 0 {
		return nil
	}
	if _, err := run(dir, tf.Setup[0], tf.Setup[1:]...); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	return nil
}

// checkRepo says what to run when this machine has no checkout of the repo, or
// one that is too old to have the tasks' commits.
func (tf *TaskFile) checkRepo(tasks []Task) error {
	repo := tf.path(tf.Repo)
	if _, err := os.Stat(repo); err != nil {
		if tf.Clone == "" {
			return err
		}
		return fmt.Errorf("no checkout of %s. Get one with\n  git clone %s %s", tf.Name, tf.Clone, repo)
	}
	for _, t := range tasks {
		for _, commit := range []string{t.Base, t.Fix} {
			if _, err := run(repo, "git", "cat-file", "-e", commit+"^{commit}"); err != nil {
				return fmt.Errorf("%s: %s has no commit %s. Get it with\n  git -C %s fetch", t.label(), repo, commit, repo)
			}
		}
	}
	return nil
}

// path resolves p against the task file's directory.
func (tf *TaskFile) path(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(tf.dir, p)
}
