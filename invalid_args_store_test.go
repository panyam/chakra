package agent_test

import (
	"context"
	"encoding/json"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
)

// A run with repaired arguments goes through the real store too. A durable
// backend encodes its records.
func TestInvalidArgs_RunGoesThroughTheStore(t *testing.T) {
	result, events := agent.RunInvalidArgsTurn(t)
	run := agent.Run{
		ID:       "run-1",
		Messages: append([]agent.Message{{Role: agent.RoleUser, Text: "go"}}, result.Messages...),
		Events:   events,
	}
	st := store.NewInMemoryRunStore()
	ctx := context.Background()
	if _, err := st.CreateRun(ctx, agent.CreateRunRequest{RunID: "run-1"}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := st.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: "run-1", Messages: run.Messages}); err != nil {
		t.Fatalf("AppendMessages: %v", err)
	}
	if _, err := st.AppendEvents(ctx, agent.AppendEventsRequest{RunID: "run-1", Events: events}); err != nil {
		t.Fatalf("AppendEvents: %v", err)
	}
	loaded, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: "run-1"})
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if _, err := json.Marshal(loaded.Run); err != nil {
		t.Fatalf("loaded run did not marshal: %v", err)
	}
}
