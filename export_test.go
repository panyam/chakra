package agent

import "testing"

// RunInvalidArgsTurn exposes runInvalidArgsTurn to this package's external
// tests, which can import the store package.
func RunInvalidArgsTurn(t *testing.T) (*TurnResult, []Event) {
	r, ev, _ := runInvalidArgsTurn(t)
	return r, ev
}
