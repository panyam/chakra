package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// toolCount says how one tool went in a run. Calls is every call the model
// made. Refused counts the calls that came back as an error, a tool that
// doesn't exist included. Denied counts the ones an approval or a policy
// stopped. Reasons counts the refusals by their text with the details taken
// out, so the same mistake on two files counts as one reason (#769).
//
// Shell reports a command's non-zero exit as a normal result, so a failing
// test never counts as a refusal.
type toolCount struct {
	Calls   int            `json:"calls"`
	Refused int            `json:"refused"`
	Denied  int            `json:"denied"`
	Reasons map[string]int `json:"reasons,omitempty"`
}

// toolCounts is a run's counts by tool name.
type toolCounts map[string]*toolCount

func (c toolCounts) of(name string) *toolCount {
	if c[name] == nil {
		c[name] = &toolCount{}
	}
	return c[name]
}

// add counts one event. Every call ends in exactly one of these kinds, so
// counting the ends counts each call once. text is the error, when there is
// one.
func (c toolCounts) add(kind, name, text string, isError bool) {
	switch kind {
	case "tool-end":
	case "tool-error", "tool-unavailable":
		isError = true
	case "tool-denied":
		c.of(name).Denied++
		isError = false
	case "tool-cancelled":
		isError = false
	default:
		return
	}
	t := c.of(name)
	t.Calls++
	if !isError {
		return
	}
	t.Refused++
	if t.Reasons == nil {
		t.Reasons = map[string]int{}
	}
	t.Reasons[reason(text)]++
}

var (
	quotedRE = regexp.MustCompile("\"[^\"]*\"|`[^`]*`")
	pathRE   = regexp.MustCompile(`\S*/\S*|\b[\w-]+\.(go|md|json|ts|js|css|html|proto|txt|sum|mod|ya?ml)\b:?`)
	hashRE   = regexp.MustCompile(`\b[0-9a-f]{8,}\b`)
	numberRE = regexp.MustCompile(`\d+`)
)

// maxReason keeps a reason to one readable line.
const maxReason = 100

// reason is a refusal's first line with its paths, hashes, quoted text and
// numbers taken out.
func reason(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = quotedRE.ReplaceAllString(line, "…")
	line = pathRE.ReplaceAllString(line, "<path>")
	line = hashRE.ReplaceAllString(line, "<hash>")
	line = numberRE.ReplaceAllString(line, "N")
	if r := []rune(line); len(r) > maxReason {
		line = string(r[:maxReason]) + "…"
	}
	return line
}

// runFile is run.json, which `make bench-ingest` reads. It has the fields of
// armrun.WriteRun's file, and each row adds tools.
type runFile struct {
	Bench   string    `json:"bench"`
	Live    string    `json:"live"`
	Commit  string    `json:"commit,omitempty"`
	Started time.Time `json:"started"`
	Rows    []runRow  `json:"rows"`
}

// runRow is one task. Setup is <arm>/<connection>.
type runRow struct {
	Task   string             `json:"task"`
	Setup  string             `json:"setup"`
	Scores map[string]float64 `json:"scores"`
	Tools  toolCounts         `json:"tools,omitempty"`
}

// scores are the task's grades, each from 0 to 1. spec is the share of its
// cases that passed, and a task with no spec has none.
func (r result) scores() map[string]float64 {
	s := map[string]float64{"tests": 0, "pr_tests": 0}
	if r.Tests {
		s["tests"] = 1
	}
	if r.PRTests {
		s["pr_tests"] = 1
	}
	if r.Spec != nil && r.Spec.Total > 0 {
		s["spec"] = float64(r.Spec.Pass) / float64(r.Spec.Total)
	}
	return s
}

// writeRun saves the finished tasks of a live run. It is called after each
// task, so a run that stops early keeps what it has.
func writeRun(dir, live, arm, commit string, started time.Time, results []result) error {
	doc := runFile{Bench: "coding", Live: live, Commit: commit, Started: started}
	for _, r := range results {
		doc.Rows = append(doc.Rows, runRow{
			Task:   strconv.Itoa(r.Issue),
			Setup:  arm + "/" + live,
			Scores: r.scores(),
			Tools:  r.Tools,
		})
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "run.json"), append(b, '\n'), 0o644)
}

// armOf names what a run offered: the edit tools its workspace file sets, or
// "default" when it sets none, and "+spec-given" when the prompt had the
// spec's names.
func armOf(workspace string, specGiven bool) (string, error) {
	b, err := os.ReadFile(workspace)
	if err != nil {
		return "", err
	}
	var ws struct {
		EditTools []string `json:"editTools"`
	}
	if err := json.Unmarshal(b, &ws); err != nil {
		return "", err
	}
	arm := "default"
	if len(ws.EditTools) > 0 {
		arm = strings.Join(slices.Sorted(slices.Values(ws.EditTools)), "+")
	}
	if specGiven {
		arm += "+spec-given"
	}
	return arm, nil
}
