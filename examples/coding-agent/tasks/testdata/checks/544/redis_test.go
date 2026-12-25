// Behavior checks for #544, for the Redis store on miniredis. Base-era
// names: redisstore.New, agent.RunStore with its requests. The issue gives
// agent.RunDeleter, DeleteRun(ctx, DeleteRunRequest) and
// agent.DeleteRunRequest. The request's run-id field is set by reflection,
// so the check doesn't depend on what the fix calls it.
package redisstore_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	agent "github.com/panyam/chakra"
	redisstore "github.com/panyam/chakra/store/redis"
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


// checkDeleteAcrossRestart fills two runs in open(), deletes one, and checks
// it is gone and the other kept, in that store and in a second open() over
// the same data, as after a restart.
func checkDeleteAcrossRestart(t *testing.T, open func() agent.RunStore) {
	ctx := context.Background()
	s := open()
	d, ok := s.(agent.RunDeleter)
	if !ok {
		t.Fatalf("%T is not an agent.RunDeleter", s)
	}
	checkFill(t, s, "gone")
	checkFill(t, s, "kept")
	if _, err := d.DeleteRun(ctx, checkDeleteRequest(t, "gone")); err != nil {
		t.Fatalf("DeleteRun: %v", err)
	}
	for name, st := range map[string]agent.RunStore{"same store": s, "after a restart": open()} {
		if r, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: "gone"}); err != nil || r.Found {
			t.Errorf("%s: LoadRun of the deleted run = Found %v, %v", name, r.Found, err)
		}
		if checkListed(t, st, "gone") {
			t.Errorf("%s: ListRuns still lists the deleted run", name)
		}
		if r, err := st.LoadRun(ctx, agent.LoadRunRequest{RunID: "kept"}); err != nil || !r.Found || len(r.Run.Messages) != 1 {
			t.Errorf("%s: the other run = Found %v, %d messages, %v", name, r.Found, len(r.Run.Messages), err)
		}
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

// TestCheckRedisDeleteRun: the Redis store is a RunDeleter, and a deleted
// run stays gone for a new client over the same server.
func TestCheckRedisDeleteRun(t *testing.T) {
	mr := miniredis.RunT(t)
	checkDeleteAcrossRestart(t, func() agent.RunStore {
		client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { client.Close() })
		return redisstore.New(client)
	})
}
