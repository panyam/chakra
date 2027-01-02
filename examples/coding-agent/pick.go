package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
)

// pick lists candidate tasks from merged PRs: each closed exactly one issue
// and changed at least one test file, by the task file's TestMatch. It writes them as a task list to w,
// for a person to choose from. A PR whose grade would come from a model or a
// benchmark run usually has no test file, so this filter drops most of them.
func pick(w io.Writer, tf *TaskFile, limit int) error {
	repo := tf.path(tf.Repo)
	match, err := regexp.Compile(cmp.Or(tf.TestMatch, `_test\.go$`))
	if err != nil {
		return fmt.Errorf("testMatch: %w", err)
	}
	out, err := run(repo, "gh", "pr", "list", "--state", "merged", "--limit", fmt.Sprint(limit),
		"--json", "number,closingIssuesReferences,mergeCommit,files")
	if err != nil {
		return err
	}
	var prs []struct {
		Number  int `json:"number"`
		Closing []struct {
			Number int `json:"number"`
		} `json:"closingIssuesReferences"`
		MergeCommit struct {
			OID string `json:"oid"`
		} `json:"mergeCommit"`
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return err
	}
	var tasks []Task
	for _, pr := range prs {
		if len(pr.Closing) != 1 || pr.MergeCommit.OID == "" {
			continue
		}
		var tests, dirs []string
		for _, f := range pr.Files {
			if match.MatchString(f.Path) {
				tests = append(tests, f.Path)
				if dir := "./" + path.Dir(f.Path); !slices.Contains(dirs, dir) {
					dirs = append(dirs, dir)
				}
			}
		}
		if len(tests) == 0 {
			continue
		}
		base, err := run(repo, "git", "rev-parse", pr.MergeCommit.OID+"^1")
		if err != nil {
			return fmt.Errorf("PR #%d: %w", pr.Number, err)
		}
		issue, err := run(repo, "gh", "issue", "view", fmt.Sprint(pr.Closing[0].Number), "--json", "title,body")
		if err != nil {
			return fmt.Errorf("issue #%d: %w", pr.Closing[0].Number, err)
		}
		var iv struct{ Title, Body string }
		if err := json.Unmarshal([]byte(issue), &iv); err != nil {
			return err
		}
		tasks = append(tasks, Task{
			Issue: pr.Closing[0].Number, PR: pr.Number, Title: iv.Title, Body: iv.Body,
			Base: strings.TrimSpace(base), Fix: pr.MergeCommit.OID,
			TestFiles: tests, Test: append(slices.Clone(tf.TestPrefix), dirs...),
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(tasks)
}

// run runs a command in dir and returns its stdout. The error carries
// stderr, so a failed gh or git call says why.
func run(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
