package exec

import (
	"slices"
	"testing"
)

func TestReadOnlyPathsAreAskedForEachCommand(t *testing.T) {
	root := workspace(t)
	var locked []string
	s, err := NewSource(Config{Roots: []string{root}, Shell: &ShellConfig{}, Sandbox: Unconfined(), ReadOnly: func() []string { return locked }})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.policy(root, false).DenyWrite; len(got) != 0 {
		t.Errorf("DenyWrite = %v before anything is locked", got)
	}
	locked = []string{root + "/a_test.go"}
	if got := s.policy(root, false).DenyWrite; !slices.Equal(got, locked) {
		t.Errorf("DenyWrite = %v, want %v", got, locked)
	}
}
