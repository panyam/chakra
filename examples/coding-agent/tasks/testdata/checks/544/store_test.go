// Behavior checks for #544, for the in-memory store. Base-era names:
// store.NewInMemoryRunStore and agent.RunStore with its requests. The issue
// gives agent.RunDeleter, DeleteRun(ctx, DeleteRunRequest) and
// agent.DeleteRunRequest. The request's run-id field is set by reflection,
// so the check doesn't depend on what the fix calls it.
package store_test

import (
	"context"
	"reflect"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/store"
)

// checkDeleteRequest builds a DeleteRunRequest for id. It sets the field
// named RunID, as every base-era request names it, or else the request's only
// string field.
func checkDeleteRequest(t *testing.T, id string) agent.DeleteRunRequest {
	t.Helper()
	var req agent.DeleteRunRequest
	v := reflect.ValueOf(&req).Elem()
	if f := v.FieldByName("RunID"); f.IsValid() && f.Kind() == reflect.String {
		f.SetString(id)
		return req
	}
	var strs []reflect.Value
	for i := range v.NumField() {
		if v.Field(i).Kind() == reflect.String && v.Type().Field(i).IsExported() {
			strs = append(strs, v.Field(i))
		}
	}
	if len(strs) != 1 {
		t.Fatalf("DeleteRunRequest has no RunID field and %d string fields; can't name the run", len(strs))
	}
	strs[0].SetString(id)
	return req
}

// checkFill makes run id with a message, an event and a label.
func checkFill(t *testing.T, s agent.RunStore, id string) {
	t.Helper()
	ctx := context.Background()
	if r, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: id, Labels: map[string]string{"title": "x"}}); err != nil || !r.Created {
		t.Fatalf("CreateRun(%s) = %+v, %v", id, r, err)
	}
	if r, err := s.AppendMessages(ctx, agent.AppendMessagesRequest{RunID: id, Messages: []agent.Message{{Role: agent.RoleUser, Text: "hi"}}}); err != nil || !r.Found {
		t.Fatalf("AppendMessages = %+v, %v", r, err)
	}
	if r, err := s.AppendEvents(ctx, agent.AppendEventsRequest{RunID: id, Events: []agent.Event{{Kind: agent.EventTextDelta, Step: 1, Text: "hi"}}}); err != nil || !r.Found {
		t.Fatalf("AppendEvents = %+v, %v", r, err)
	}
}

func checkListed(t *testing.T, s agent.RunStore, id string) bool {
	t.Helper()
	r, err := s.ListRuns(context.Background(), agent.ListRunsRequest{Limit: 1000})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	for _, info := range r.Runs {
		if info.ID == id {
			return true
		}
	}
	return false
}

// TestCheckInMemoryDeleteRun: the in-memory store is a RunDeleter. A deleted
// run is gone from LoadRun and ListRuns, another run stays, and a run made
// again under the same id starts with no messages, events or labels.
func TestCheckInMemoryDeleteRun(t *testing.T) {
	ctx := context.Background()
	var s agent.RunStore = store.NewInMemoryRunStore()
	d, ok := s.(agent.RunDeleter)
	if !ok {
		t.Fatal("the in-memory RunStore is not an agent.RunDeleter")
	}
	checkFill(t, s, "gone")
	checkFill(t, s, "kept")
	if _, err := d.DeleteRun(ctx, checkDeleteRequest(t, "gone")); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	if r, err := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "gone"}); err != nil || r.Found {
		t.Fatalf("LoadRun of the deleted run = Found %v, %v", r.Found, err)
	}
	if checkListed(t, s, "gone") {
		t.Error("ListRuns still lists the deleted run")
	}
	if !checkListed(t, s, "kept") {
		t.Error("deleting one run removed another")
	}
	if r, err := s.CreateRun(ctx, agent.CreateRunRequest{RunID: "gone"}); err != nil || !r.Created {
		t.Fatalf("CreateRun under the deleted id = %+v, %v", r, err)
	}
	r, err := s.LoadRun(ctx, agent.LoadRunRequest{RunID: "gone"})
	if err != nil || !r.Found {
		t.Fatalf("LoadRun = %+v, %v", r, err)
	}
	if len(r.Run.Messages) != 0 || len(r.Run.Events) != 0 || len(r.Run.Labels) != 0 {
		t.Errorf("a run re-made under the deleted id holds %d messages, %d events, labels %v", len(r.Run.Messages), len(r.Run.Events), r.Run.Labels)
	}
}
