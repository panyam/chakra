package surfaces

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	agent "github.com/panyam/chakra"
)

// Two sessions that end a turn at the same moment both write to the file. One
// waits for the other, and neither gets "database is locked".
func TestSQLiteTakesTurnsFromSessionsThatFinishTogether(t *testing.T) {
	ctx := context.Background()
	st, err := RunStoreFromSpec("sqlite://" + filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	const sessions, turns = 6, 15
	var wg sync.WaitGroup
	for i := range sessions {
		id := fmt.Sprintf("run-%d", i)
		if _, err := st.CreateRun(ctx, agent.CreateRunRequest{RunID: id}); err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range turns {
				if _, err := st.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: id, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil {
					t.Errorf("%s: %v", id, err)
					return
				}
			}
		})
	}
	wg.Wait()
	for i := range sessions {
		resp, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: fmt.Sprintf("run-%d", i)})
		if err != nil || len(resp.Run.Messages) != turns {
			t.Errorf("run-%d holds %d messages (%v), want %d", i, len(resp.Run.Messages), err, turns)
		}
	}
}
