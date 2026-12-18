package exec

import (
	"os"
	"testing"
)

// TestMain calls HandleBridge as a program would, so bwrap can start this test
// binary as the bridge in the live tests.
func TestMain(m *testing.M) {
	HandleBridge()
	os.Exit(m.Run())
}

// withBridgeBinary sets the path HandleBridge would record, for one test.
func withBridgeBinary(t *testing.T, path string) {
	t.Helper()
	bridgeMu.Lock()
	old := bridgeSelf
	bridgeSelf = path
	bridgeMu.Unlock()
	t.Cleanup(func() {
		bridgeMu.Lock()
		bridgeSelf = old
		bridgeMu.Unlock()
	})
}
