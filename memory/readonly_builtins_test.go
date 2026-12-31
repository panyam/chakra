package memory

import (
	"context"
	"testing"

	"github.com/panyam/chakra/store"

	agent "github.com/panyam/chakra"
)

// TestBuiltinToolsDeclareReadOnly pins which agent-owned tools declare
// readOnlyHint (#99). Under read-only-auto, the tools that only read run
// without a prompt. The tools that write or start work must still ask.
func TestBuiltinToolsDeclareReadOnly(t *testing.T) {
	mem, err := NewSource(store.NewInMemoryMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	off := agent.NewOffloadingSource(agent.NewFuncSource(), func(context.Context) agent.RunBlobs {
		return agent.RunBlobs{Store: store.NewInMemoryBlobStore(), RunID: "r"}
	}, agent.OffloadConfig{})
	want := map[string]bool{
		RecallToolName:            true,
		agent.ListAgentsToolName:  true,
		agent.ReadToolResultName:  true,
		RememberToolName:          false,
		ForgetToolName:            false,
		agent.SpawnAgentToolName:  false,
		agent.AwaitAgentToolName:  false,
		agent.CancelAgentToolName: false,
	}
	got := map[string]bool{}
	for _, src := range []agent.ToolSource{mem, agent.NewSpawnSource(agent.NewAgentPool(nil)), off} {
		defs, err := src.Tools(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range defs {
			ro, _ := d.Annotations["readOnlyHint"].(bool)
			got[d.Name] = ro
		}
	}
	for name, ro := range want {
		g, ok := got[name]
		if !ok {
			t.Errorf("%s not listed", name)
			continue
		}
		if g != ro {
			t.Errorf("%s readOnlyHint = %v, want %v", name, g, ro)
		}
	}
}

func TestReadOnlyLeavesOtherToolsUnannotated(t *testing.T) {
	fs := agent.NewFuncSource()
	type in struct{}
	noop := func(context.Context, in) (string, error) { return "", nil }
	if err := agent.AddFunc(fs, "plain", "", noop); err != nil {
		t.Fatal(err)
	}
	if err := agent.AddFunc(fs, "reader", "", noop, agent.ReadOnly()); err != nil {
		t.Fatal(err)
	}
	defs, _ := fs.Tools(context.Background())
	if defs[0].Annotations != nil {
		t.Fatalf("plain tool got annotations %v, want none", defs[0].Annotations)
	}
	if ro, _ := defs[1].Annotations["readOnlyHint"].(bool); !ro {
		t.Fatalf("reader annotations = %v, want readOnlyHint true", defs[1].Annotations)
	}
}
