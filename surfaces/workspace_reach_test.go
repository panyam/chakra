package surfaces

import (
	"context"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/mcpkit/core"
)

// The checkpoint wraps the files extension, and a policy still learns what
// read_file reaches.
func TestTheWorkspaceReportsWhatReadFileReaches(t *testing.T) {
	for _, noCheckpoint := range []bool{false, true} {
		exts, err := WorkspaceExtensions(WorkspaceConfig{Roots: []string{t.TempDir()}, NoCheckpoint: noCheckpoint})
		if err != nil {
			t.Fatal(err)
		}
		args, err := core.MarshalRawJSON(map[string]string{"path": "/etc/hosts"})
		if err != nil {
			t.Fatal(err)
		}
		var got []agent.Reach
		for _, ext := range exts {
			defer ext.Close()
			if r, ok := ext.(host.ReachReporter); ok {
				got = append(got, r.Reach(context.Background(), agent.ToolCallInfo{Call: agent.ToolCall{Name: "read_file", Args: args}})...)
			}
		}
		if len(got) != 1 || got[0].Where != agent.ReachOutside {
			t.Errorf("NoCheckpoint %v: reported %v, want one path outside", noCheckpoint, got)
		}
	}
}
