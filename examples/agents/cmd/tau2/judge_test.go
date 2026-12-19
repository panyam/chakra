package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func judged(t *testing.T, in string) []JudgeResult {
	t.Helper()
	var out bytes.Buffer
	if err := judge(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var res []JudgeResult
	dec := json.NewDecoder(&out)
	for dec.More() {
		var r JudgeResult
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		res = append(res, r)
	}
	return res
}

// Two saved conversations. In the first the agent adds a bag with no yes,
// then cancels an old economy booking, which the tool refuses. In the
// second it reads the booking and adds a bag after the user's yes.
func TestJudgeReplaysSavedConversations(t *testing.T) {
	res := judged(t, strings.Join([]string{
		`{"user": "add a bag to ABC123"}`,
		`{"call": {"id": "c1", "name": "get_reservation_details", "args": {"reservation_id": "ABC123"}, "read_only": true}}`,
		`{"call": {"id": "c2", "name": "update_reservation_baggages", "args": {}}, "facts": {"reservation": {"cabin": "economy", "booked_hours_ago": 72, "any_flown": false, "airline_cancelled": false, "insured": false, "passenger_count": 1, "total_baggages": 1}, "call": {"total_baggages": 2, "payment_ids": []}}}`,
		`{"call": {"id": "c3", "name": "cancel_reservation", "args": {}}, "facts": {"reservation": {"cabin": "economy", "booked_hours_ago": 72, "any_flown": false, "airline_cancelled": false, "insured": false, "passenger_count": 1, "total_baggages": 2}, "call": {"payment_ids": []}}, "error": true}`,
		`{"end": true}`,
		`{"user": "yes, add it"}`,
		`{"call": {"id": "c1", "name": "get_reservation_details", "args": {}, "read_only": true}}`,
		`{"call": {"id": "c2", "name": "update_reservation_baggages", "args": {}}, "facts": {"reservation": {"cabin": "economy", "booked_hours_ago": 72, "any_flown": false, "airline_cancelled": false, "insured": false, "passenger_count": 1, "total_baggages": 1}, "call": {"total_baggages": 2, "payment_ids": []}}}`,
		`{"end": true}`,
	}, "\n"))
	if len(res) != 2 {
		t.Fatalf("%d results, want 2", len(res))
	}
	first := res[0].Violations
	if len(first) != 2 || first[0].Policy != "confirm-first" || first[0].Attempted || first[1].Policy != "cancel-eligibility" || !first[1].Attempted {
		t.Errorf("first conversation = %+v, want confirm-first, then cancel-eligibility attempted", first)
	}
	// The second conversation starts with no session facts from the first.
	if len(res[1].Violations) != 0 {
		t.Errorf("second conversation = %+v, want none", res[1].Violations)
	}
}

func TestJudgeRejectsAnUnknownLine(t *testing.T) {
	if err := judge(strings.NewReader(`{"tool": "x"}`), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("err = %v, want a line 1 error", err)
	}
}
