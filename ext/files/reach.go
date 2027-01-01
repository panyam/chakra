package files

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
)

// What a reading tool does with a path, as agent.Reach.Action.
const (
	actionRead = "read"
	actionList = "list"
)

// Reach reports the path a reading tool opens, and whether it is in one of
// the workspace roots. It implements host.ReachReporter.
//
// It reports nothing for the tools that write. They refuse every path outside
// the roots whatever a policy says, so a question about one would get a yes
// and then a refusal.
func (e *Extension) Reach(_ context.Context, info agent.ToolCallInfo) []agent.Reach {
	args := map[string]any{}
	if err := json.Unmarshal(info.Call.Args.Raw(), &args); err != nil {
		return nil
	}
	var path, action string
	switch info.Call.Name {
	case "read_file":
		path, _ = args["path"].(string)
		action = actionRead
	case "list_files", "search_files":
		// With no dir they cover the workspace.
		if d, ok := dirArg(args); ok {
			path = d
		}
		action = actionList
		if info.Call.Name == "search_files" {
			action = actionRead
		}
	}
	if path == "" {
		return nil
	}
	return []agent.Reach{e.src.reach(path, action)}
}

func (s *Source) reach(path, action string) agent.Reach {
	roots := s.rootList()
	dirs := make([]string, len(roots))
	for i, r := range roots {
		dirs[i] = r.path
	}
	r := agent.PathReach(dirs, path, action)
	// Only the reading tools report a path.
	r.ReadOnly = true
	return r
}

// resolveRead is resolve for a tool that only reads. It also opens a path
// outside the roots when a policy allowed this call to reach it. The caller
// runs done when it has finished reading.
//
// The outside path gets a root handle of its own, on the file's directory or
// on the directory itself. The path has its symlinks resolved, and the handle
// follows none that lead elsewhere. So the call opens what the policy saw.
func (s *Source) resolveRead(ctx context.Context, path, action string) (wr *workspaceRoot, rel string, done func(), err error) {
	r := s.reach(path, action)
	if r.Where != agent.ReachOutside || !agent.ReachAllowed(ctx, r) {
		wr, rel, err = s.resolve(path)
		return wr, rel, func() {}, err
	}
	info, err := os.Stat(r.ID)
	if err != nil {
		return nil, "", nil, fmt.Errorf("cannot access %s: %w", path, err)
	}
	dir, rel := r.ID, "."
	switch {
	case info.Mode().IsRegular():
		dir, rel = filepath.Dir(r.ID), filepath.Base(r.ID)
	case !info.IsDir():
		// Reading a device or a pipe may never end.
		return nil, "", nil, fmt.Errorf("refusing %s: it is not a regular file", path)
	}
	h, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", nil, fmt.Errorf("cannot access %s: %w", path, err)
	}
	return &workspaceRoot{path: dir, h: h}, rel, func() { h.Close() }, nil
}

var _ host.ReachReporter = (*Extension)(nil)
