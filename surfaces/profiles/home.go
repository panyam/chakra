package profiles

import (
	"os"
	"path/filepath"
)

// chakra keeps the user's own files in ~/.chakra, and each profile in a folder
// under profiles there. Until #811 both sat directly in ~/.agentchat.
const (
	homeDir     = ".chakra"
	profilesDir = "profiles"
	oldHomeDir  = ".agentchat"
)

// File is the path of a file the user keeps for chakra, such as
// exercise-agents.json. That is ~/.chakra/<name>, or ~/.agentchat/<name> when
// only that one exists.
func File(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(homeDir, name)
	}
	path, _ := pick(filepath.Join(home, homeDir, name), filepath.Join(home, oldHomeDir, name))
	return path
}

// pick returns path, or old when only old exists. Nothing moves the old one,
// since a server may have its database open.
func pick(path, old string) (string, bool) {
	if _, err := os.Stat(path); err == nil {
		return path, false
	}
	if _, err := os.Stat(old); err != nil {
		return path, false
	}
	return old, true
}
