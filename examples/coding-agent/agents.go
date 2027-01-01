package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// agent is a coding agent the exercise can run. Every agent gets the same
// prompt in the same tree, and its change gets the same grade.
type agent interface {
	// command is the program to run in the tree, and its environment. A nil
	// environment is this process's own. Its stdout is the transcript.
	command(agentRun) (argv, env []string, err error)
	// read fills a result's counts from the transcript. It fails when the
	// transcript shows no finished run to grade.
	read(transcript string, res *result) error
}

// agentRun is one task for an agent.
type agentRun struct {
	tasks *TaskFile
	// tree is the task's checkout. dir is where the run's own files go.
	tree, dir string
	prompt    string
	options
}

// newAgent is the agent called name, on model or on its default.
func newAgent(name, model string) (agent, error) {
	switch name {
	case "agentchat":
		if model != "" {
			return nil, errors.New("-model is for codex and claude; -live picks agentchat's connection")
		}
		return agentchat{}, nil
	case "codex":
		if os.Getenv("OPENAI_API_KEY") == "" {
			return nil, errors.New("-agent codex needs OPENAI_API_KEY")
		}
		if model == "" {
			model = "gpt-5.5"
		}
		return codex{model}, onPath(name)
	case "claude":
		return claudeCode{model}, onPath(name)
	}
	return nil, fmt.Errorf("-agent %q, want agentchat, codex or claude", name)
}

func onPath(name string) error {
	_, err := exec.LookPath(name)
	return err
}

// goCaches makes a build cache under out, and finds the user's module cache.
func goCaches(out string) (build, mod string, err error) {
	if build, err = filepath.Abs(filepath.Join(out, "go-build")); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(build, 0o755); err != nil {
		return "", "", err
	}
	b, err := exec.Command("go", "env", "GOMODCACHE").Output()
	return build, strings.TrimSpace(string(b)), err
}

// offline sends every request that leaves the machine to a proxy that isn't
// there. A closed issue's fix is on GitHub.
var offline = []string{
	"HTTP_PROXY=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9", "ALL_PROXY=http://127.0.0.1:9",
	"http_proxy=http://127.0.0.1:9", "https_proxy=http://127.0.0.1:9", "all_proxy=http://127.0.0.1:9",
	"NO_PROXY=localhost,127.0.0.1,::1", "no_proxy=localhost,127.0.0.1,::1",
}

var secretRE = regexp.MustCompile(`(?i)key|secret|token|password`)

// environ is this process's environment without the variables that start with
// one of prefixes, and without any that look like a secret. The agent's
// commands can read its environment.
func environ(prefixes ...string) []string {
	var env []string
next:
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); secretRE.MatchString(name) {
			continue
		}
		for _, p := range prefixes {
			if strings.HasPrefix(kv, p) {
				continue next
			}
		}
		env = append(env, kv)
	}
	return env
}

// eachLine calls fn with each line of a file.
func eachLine(path string, fn func([]byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		if err := fn(sc.Bytes()); err != nil {
			return err
		}
	}
	return sc.Err()
}
