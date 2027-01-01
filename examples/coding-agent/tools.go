package main

import (
	"encoding/json"
	"fmt"
	"maps"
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

// runRow is one task. Setup is <arm>/<connection>. Error is set when the agent
// never took a step, such as on a bad key or config. That says nothing about
// the model, so the history leaves the row out.
type runRow struct {
	Task   string             `json:"task"`
	Setup  string             `json:"setup"`
	Scores map[string]float64 `json:"scores"`
	Tools  toolCounts         `json:"tools,omitempty"`
	Error  string             `json:"error,omitempty"`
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
		lost := ""
		if r.Steps == 0 {
			lost = fmt.Sprintf("the agent took no step, exit %d", r.ExitCode)
		}
		doc.Rows = append(doc.Rows, runRow{
			Error:  lost,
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

// connectionsFile is the part of a host config this command reads. Editing
// works on the whole file, so the rest of it is kept.
type connectionsFile struct {
	Connections struct {
		Active      string `json:"active"`
		Connections map[string]struct {
			EditTools []string `json:"editTools"`
		} `json:"connections"`
	} `json:"connections"`
}

// armOf names what a run offered: the edit tools its connection sets, or its
// workspace file's when the connection sets none, or both of files' own
// defaults. They are spelled out even then, so a rerun of the arm passes them
// and gets the same tools whatever the connection is set to by then. It adds
// "+checks" when the workspace file runs a check or formatter after each edit,
// and "+spec-given" when the prompt had the spec's names.
func armOf(config, workspace, connection string, specGiven bool) (string, error) {
	var c connectionsFile
	if err := readJSON(config, &c); err != nil {
		return "", err
	}
	var ws struct {
		EditTools []string `json:"editTools"`
		Exec      struct {
			Checks     []any `json:"checks"`
			Formatters []any `json:"formatters"`
		} `json:"exec"`
	}
	if err := readJSON(workspace, &ws); err != nil {
		return "", err
	}
	tools := []string{"edit_file", "apply_patch"}
	if ws.EditTools != nil {
		tools = ws.EditTools
	}
	if own := c.Connections.Connections[connection].EditTools; own != nil {
		tools = own
	}
	arm := strings.Join(slices.Sorted(slices.Values(tools)), "+")
	if len(ws.Exec.Checks)+len(ws.Exec.Formatters) > 0 {
		arm += "+checks"
	}
	if specGiven {
		arm += "+spec-given"
	}
	return arm, nil
}

// withEditTools copies config into dir with connection's editTools set, and
// returns the copy's path. An empty connection means the active one.
func withEditTools(config, dir, connection string, tools []string) (string, error) {
	var c connectionsFile
	if err := readJSON(config, &c); err != nil {
		return "", err
	}
	if connection == "" {
		connection = c.Connections.Active
	}
	if _, ok := c.Connections.Connections[connection]; !ok {
		return "", fmt.Errorf("-edit-tools: %s has no connection %q", config, connection)
	}
	var doc map[string]any
	if err := readJSON(config, &doc); err != nil {
		return "", err
	}
	conn := doc["connections"].(map[string]any)["connections"].(map[string]any)[connection].(map[string]any)
	conn["editTools"] = tools
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "config.json")
	return path, os.WriteFile(path, append(b, '\n'), 0o644)
}

// withChecks copies workspace into dir with the fields of the checks file added
// to its exec section, and returns the copy's path.
func withChecks(workspace, checks, dir string) (string, error) {
	var doc, add map[string]any
	if err := readJSON(workspace, &doc); err != nil {
		return "", err
	}
	if err := readJSON(checks, &add); err != nil {
		return "", err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	ec, _ := doc["exec"].(map[string]any)
	if ec == nil {
		ec = map[string]any{}
		doc["exec"] = ec
	}
	maps.Copy(ec, add)
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(filepath.Join(dir, "workspace.json"))
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, append(b, '\n'), 0o644)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
