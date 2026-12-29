package agent

import (
	"encoding/json"
	"testing"
)

// Say a client on another machine decodes a turn that had no schema. An
// absent RawJSON written as null reads back as four bytes, so the client
// would take the turn for one with a structured answer.
func TestAbsentRawJSONStaysAbsentAfterJSON(t *testing.T) {
	b, err := json.Marshal(TurnResult{Text: "done"})
	if err != nil {
		t.Fatal(err)
	}
	var res TurnResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	if res.Structured.Len() != 0 {
		t.Errorf("Structured decoded as %s, want absent. Wire: %s", res.Structured.Raw(), b)
	}

	if b, err = json.Marshal(Signal{}); err != nil {
		t.Fatal(err)
	}
	var sig Signal
	if err := json.Unmarshal(b, &sig); err != nil {
		t.Fatal(err)
	}
	if sig.Data.Len() != 0 {
		t.Errorf("Signal.Data decoded as %s, want absent. Wire: %s", sig.Data.Raw(), b)
	}
}
