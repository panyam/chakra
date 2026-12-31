//go:build !unix

package profiles

import (
	"errors"
	"os"
)

var errLocked = errors.New("locked by another process")

// lock takes no lock here, so a second server on one profile isn't noticed.
// agentchat up and down refuse to run on these systems.
func lock(path string, _ bool) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}
