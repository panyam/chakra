package main

import (
	"strings"
	"testing"
)

func TestDevRules(t *testing.T) {
	list := `settings:
  prefix_logs: true
rules:
  # a comment
  - name: build
    watch:
      - action: include
        patterns: ["**/*.go"]
    commands: ["scripts/build.sh"]

  - name: "docs"
    commands:
      - sh serve.sh docs
`
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{".devloop.yaml": list})
	rules, err := devRules(testLab(t, dir))
	if err != nil || len(rules) != 2 {
		t.Fatalf("devRules = %+v, %v", rules, err)
	}
	if r := rules[0]; r.Name != "build" || len(r.Commands) != 1 || r.Commands[0] != "scripts/build.sh" || !strings.Contains(r.Text, "**/*.go") {
		t.Errorf("the first rule = %+v", r)
	}
	if r := rules[1]; r.Name != "docs" || len(r.Commands) != 1 || r.Commands[0] != "sh serve.sh docs" {
		t.Errorf("the second rule = %+v", r)
	}

	writeFiles(t, dir, map[string]string{".devloop.yaml": "rules:\n  build:\n    commands:\n      - x\n"})
	if _, err := devRules(testLab(t, dir)); err == nil || !strings.Contains(err.Error(), "aren't a list") {
		t.Errorf("a mapping of rules: %v", err)
	}
}
