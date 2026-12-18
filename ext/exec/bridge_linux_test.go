package exec

import (
	"os"
	osexec "os/exec"
	"strings"
	"testing"
)

// A detached command's wrapper writes its exit code to fd 3, and under bwrap
// the bridge sits between them. The descriptor has to reach the command under
// the same number. The bridge runs as its own process here, as under bwrap.
func TestBridgePassesInheritedDescriptorsThrough(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := osexec.Command(self, bridgeArgv(self, "/nonexistent.sock", freeAddr(t), helperArgv(t, "writefd", "3", "exit 0"))[1:]...)
	cmd.ExtraFiles = []*os.File{w}
	out, err := cmd.CombinedOutput()
	w.Close()
	got := make([]byte, 16)
	n, _ := r.Read(got)
	if err != nil || string(got[:n]) != "exit 0" {
		t.Errorf("bridge: %v %s; the command wrote %q to fd 3", err, strings.TrimSpace(string(out)), got[:n])
	}
}
