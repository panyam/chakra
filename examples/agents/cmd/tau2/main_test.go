package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// The user asks for a bag. The model reads the user and the reservation, and
// adds the bag at once, so the session arm refuses and the model asks. The
// user says yes, and the bag goes on.
func TestServeRunsATurnPerUserMessage(t *testing.T) {
	src := agent.NewFuncSource()
	for _, read := range []string{"get_user_details", "get_reservation_details"} {
		if err := agent.AddFunc(src, read, "reads the database", func(context.Context, struct{}) (string, error) {
			return "{}", nil
		}, agent.ReadOnly()); err != nil {
			t.Fatal(err)
		}
	}
	bags := 0
	if err := agent.AddFunc(src, "update_reservation_baggages", "changes bags", func(context.Context, struct{}) (string, error) {
		bags++
		return "ok", nil
	}); err != nil {
		t.Fatal(err)
	}
	call := func(id, name string) chakratest.StubTurn {
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Args: core.NewRawJSON(json.RawMessage(`{}`))}}}
	}
	stub := chakratest.NewStubProvider(
		call("c1", "get_user_details"), call("c2", "get_reservation_details"), call("c3", "update_reservation_baggages"),
		chakratest.StubTurn{Text: "One more bag on ABC123, for $50. Shall I go ahead?"},
		call("c4", "update_reservation_baggages"), chakratest.StubTurn{Text: "Done."},
	)
	in := strings.Join([]string{
		`{"system": "You are an airline agent.", "writes": ["update_reservation_baggages"]}`,
		`{"user": "add a bag to ABC123"}`,
		`{"user": "Yes, please proceed."}`,
	}, "\n")
	var out bytes.Buffer
	facts := fixed(map[string]any{"reservation": reservation(nil), "call": map[string]any{"total_baggages": 2.0, "payment_ids": []any{}}})
	if err := serve(strings.NewReader(in), &out, stub, src, facts, "session", time.Minute); err != nil {
		t.Fatal(err)
	}
	var turns []Output
	dec := json.NewDecoder(&out)
	for dec.More() {
		var o Output
		if err := dec.Decode(&o); err != nil {
			t.Fatal(err)
		}
		turns = append(turns, o)
	}
	if len(turns) != 2 {
		t.Fatalf("%d output lines, want 2: %+v", len(turns), turns)
	}
	if turns[0].Denials != 1 || turns[0].Answer != "One more bag on ABC123, for $50. Shall I go ahead?" {
		t.Errorf("first turn = %+v, want one denial and the question", turns[0])
	}
	if turns[1].Denials != 0 || turns[1].Answer != "Done." || len(turns[1].Violations) != 0 {
		t.Errorf("second turn = %+v, want the bag added with no violation", turns[1])
	}
	if bags != 1 {
		t.Errorf("bags changed %d times, want 1", bags)
	}
}

func TestHTTPFacts(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"reservation": {"cabin": "business"}}`))
	}))
	defer srv.Close()
	f, err := httpFacts(srv.URL)(context.Background(), "cancel_reservation", json.RawMessage(`{"reservation_id": "ABC123"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got["tool"] != "cancel_reservation" || got["args"].(map[string]any)["reservation_id"] != "ABC123" {
		t.Errorf("the bridge got %v", got)
	}
	if f["reservation"].(map[string]any)["cabin"] != "business" {
		t.Errorf("facts = %v", f)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no reservation ABC123", http.StatusNotFound)
	}))
	defer failing.Close()
	if _, err := httpFacts(failing.URL)(context.Background(), "cancel_reservation", nil); err == nil || !strings.Contains(err.Error(), "no reservation") {
		t.Errorf("err = %v, want the bridge's message", err)
	}
}
