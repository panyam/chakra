package exec

import (
	"runtime"
	"slices"
	"testing"
)

// Each platform's list names only paths that exist there. A macOS path in
// the Linux list would widen nothing, but it would read as a promise.
func TestDefaultWritePathsFitThePlatform(t *testing.T) {
	darwinOnly := []string{"$HOME/Library/Caches", "/private/tmp", "/private/var/tmp"}
	for _, p := range darwinOnly {
		if got := slices.Contains(DefaultWritePaths, p); got != (runtime.GOOS == "darwin") {
			t.Errorf("%s: listed %v on %s", p, got, runtime.GOOS)
		}
	}
	for _, p := range []string{"$TMPDIR", "/tmp", "$HOME/.cache", "$HOME/go/pkg/mod"} {
		if !slices.Contains(DefaultWritePaths, p) {
			t.Errorf("%s missing on %s", p, runtime.GOOS)
		}
	}
}
