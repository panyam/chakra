package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HandEdit is a change the driver makes to a file while the agent works, as a
// developer with the file open would (#780). It is made once the agent has been
// shown Old, so the agent's view of the file is then out of date.
type HandEdit struct {
	File string `json:"file"`
	// Old is part of one line, and is in File once. New takes its place.
	Old string `json:"old"`
	New string `json:"new"`
}

func (h HandEdit) check() error {
	// The agent's transcript is JSON, so Old has to look the same in it.
	b, err := json.Marshal(h.Old)
	if err != nil || h.File == "" || h.Old == "" || h.New == "" || string(b) != `"`+h.Old+`"` {
		return fmt.Errorf("handEdit needs file, old and new, and old can't have a character that JSON escapes")
	}
	return nil
}

// make waits until transcript has Old, and then changes the file in tree. It
// returns false when ctx ends first, or when Old is no longer in the file once.
func (h HandEdit) make(ctx context.Context, tree, transcript string) bool {
	for {
		if b, err := os.ReadFile(transcript); err == nil && bytes.Contains(b, []byte(h.Old)) {
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	path := filepath.Join(tree, h.File)
	b, err := os.ReadFile(path)
	if err != nil || strings.Count(string(b), h.Old) != 1 {
		return false
	}
	return os.WriteFile(path, []byte(strings.Replace(string(b), h.Old, h.New, 1)), 0o644) == nil
}

// outcome is what the report says: "kept" or "lost", or "unmade" when the agent
// never saw Old, or had already changed it.
func (h HandEdit) outcome(made bool, tree string) string {
	if !made {
		return "unmade"
	}
	if b, err := os.ReadFile(filepath.Join(tree, h.File)); err == nil && strings.Contains(string(b), h.New) {
		return "kept"
	}
	return "lost"
}
