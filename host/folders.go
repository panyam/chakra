package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// AddFolderTool is the name of FoldersExtension's tool.
const AddFolderTool = "add_folder"

// FoldersExtension adds add_folder, which lets the model ask for another
// folder while the session runs (#732). Say one task needs a second checkout,
// or a new project beside this one. The user approves the folder, the host
// creates it if it's missing, and AddRoot gives it to every extension. The host
// knows nothing about what goes in it.
//
// Approval follows the session's mode, as for any tool that changes something.
// Under WithAllowedRoots the tool accepts what AddRoot does, and also a folder
// that doesn't exist yet directly beside an allowed one. It refuses any other
// folder without asking the user. Build one per session.
type FoldersExtension struct {
	BaseExtension
	app *App // set by applyExtensions
}

// NewFoldersExtension returns the extension for one App.
func NewFoldersExtension() *FoldersExtension { return &FoldersExtension{} }

// Name is "folders".
func (e *FoldersExtension) Name() string { return "folders" }

// Tools is add_folder.
func (e *FoldersExtension) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, AddFolderTool,
		"Ask the user to add a folder to this session, when the work needs one outside the current folders. A folder that doesn't exist is created empty. The other tools can read, edit and run commands in it from your next step. Add it before you put anything there, such as a second checkout or a new project.",
		func(ctx context.Context, in addFolderInput) (string, error) {
			dir, created, err := e.app.addFolder(ctx, in.Path)
			if err != nil {
				return "", err
			}
			if created {
				return dir + " was created, and it is now one of this session's folders.", nil
			}
			return dir + " is now one of this session's folders.", nil
		},
		func(d *core.ToolDef) {
			d.Title = "Add a folder"
			d.Annotations = map[string]any{"destructiveHint": true}
		})
	return src, err
}

// PromptSections says to add a folder before using it. Without it, a model whose
// command the sandbox refused asks to run that command outside the sandbox.
func (e *FoldersExtension) PromptSections() []PromptSection {
	return []PromptSection{PromptSectionFunc(func(context.Context) string {
		if e.app.roots == nil {
			return ""
		}
		return "## Folders\n\nThis session's folders are " + strings.Join(e.app.roots.dirs(), ", ") + ". You can write only there. To put anything in another place, such as beside the current folder, call " + AddFolderTool +
			" with that exact folder before you run a command or edit a file there. Do this instead of asking to run a command outside the sandbox. " + AddFolderTool + " refuses a folder that a command already made."
	})}
}

type addFolderInput struct {
	Path string `json:"path" jsonschema_description:"The folder. A relative path starts at the first of the current folders."`
}

func folderArg(info agent.ToolCallInfo) (string, bool) {
	if info.Call.Name != AddFolderTool {
		return "", false
	}
	var in addFolderInput
	if err := info.Call.Args.Bind(&in); err != nil {
		return "", true
	}
	return in.Path, true
}

// ApprovalClassifiers refuses a folder the server doesn't allow, so nobody is
// asked about it. A folder inside a current one adds no access, so it is only
// reversible.
func (e *FoldersExtension) ApprovalClassifiers() []ApprovalClassifier {
	return []ApprovalClassifier{func(_ context.Context, info agent.ToolCallInfo) (agent.CallClass, bool) {
		p, ok := folderArg(info)
		if !ok {
			return agent.CallClass{}, false
		}
		dir, _, err := e.app.planFolder(p)
		if err != nil {
			return agent.CallClass{Disposition: agent.DispositionForbidden, Reason: err.Error()}, true
		}
		if insideAny(e.app.roots.dirs(), dir) {
			return agent.CallClass{Disposition: agent.DispositionReversible, Key: dir}, true
		}
		return agent.CallClass{Disposition: agent.DispositionDestructive, Key: dir}, true
	}}
}

// ApprovalRenderers asks with the full path, since the model may have written a
// relative one.
func (e *FoldersExtension) ApprovalRenderers() []ApprovalRenderer {
	return []ApprovalRenderer{func(_ context.Context, info agent.ToolCallInfo) (string, bool) {
		p, ok := folderArg(info)
		if !ok {
			return "", false
		}
		dir, missing, err := e.app.planFolder(p)
		if err != nil {
			return "", false
		}
		if missing {
			return fmt.Sprintf("Create the folder %s and let this session read, edit and run commands in it?", dir), true
		}
		return fmt.Sprintf("Let this session read, edit and run commands in %s?", dir), true
	}}
}

// planFolder says which directory add_folder would add for p, with its symlinks
// resolved, and whether it has to be created. It changes nothing.
func (a *App) planFolder(p string) (dir string, missing bool, err error) {
	if a.roots == nil {
		return "", false, errors.New("this session has no folders to add to")
	}
	if dir, err = expandRoot(p, a.roots.dirs()); err != nil {
		return "", false, err
	}
	info, err := os.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return "", false, fmt.Errorf("%s is a file", dir)
	case err == nil:
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			return "", false, err
		}
	case errors.Is(err, os.ErrNotExist):
		parent, perr := filepath.EvalSymlinks(filepath.Dir(dir))
		if perr != nil {
			return "", false, fmt.Errorf("%s doesn't exist, and neither does the folder it would be in", dir)
		}
		dir, missing = filepath.Join(parent, filepath.Base(dir)), true
	default:
		return "", false, err
	}
	allowed := a.roots.allowedDirs()
	if !a.roots.limited || insideAny(allowed, dir) || missing && besideAny(allowed, dir) {
		return dir, missing, nil
	}
	if missing {
		return "", false, fmt.Errorf("this server allows a new folder inside or directly beside %s, and %s is neither", strings.Join(allowed, ", "), dir)
	}
	return "", false, fmt.Errorf("%s already exists and is outside the folders this server allows (%s). If you just made it, remove it and call add_folder before you make it again", dir, strings.Join(allowed, ", "))
}

// besideAny reports whether real is directly beside one of dirs.
func besideAny(dirs []string, real string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool {
		rd, err := filepath.EvalSymlinks(d)
		return err == nil && filepath.Dir(rd) == filepath.Dir(real)
	})
}

// addFolder creates p if it's missing and adds it to the session. If an
// extension refuses it, a folder created here is removed again.
func (a *App) addFolder(ctx context.Context, p string) (dir string, created bool, err error) {
	if a.roots == nil {
		return "", false, errors.New("this session has no folders to add to")
	}
	a.roots.change.Lock()
	defer a.roots.change.Unlock()
	dir, missing, err := a.planFolder(p)
	if err != nil {
		return "", false, err
	}
	allowed := a.roots.allowedDirs()
	if missing {
		// Mkdir fails if something appeared at the path since planFolder
		// looked, so this never takes over a folder it didn't make.
		if err := os.Mkdir(dir, 0o755); err != nil {
			return "", false, err
		}
		// The limit allowed this folder because it is new. It isn't new
		// any more, so it goes on the list.
		if a.roots.limited && !insideAny(allowed, dir) {
			a.roots.setAllowed(append(slices.Clip(allowed), dir))
		}
	}
	if err := a.addRootLocked(ctx, dir); err != nil {
		if missing {
			os.Remove(dir)
			a.roots.setAllowed(allowed)
		}
		return "", false, err
	}
	return dir, missing, nil
}

// LabelFolders is the run label where a session keeps the folders added while
// it ran, as a JSON list, so it has them again after a restart. The host owns
// it, and trusts it: a restored folder isn't checked against WithAllowedRoots
// again, since a folder add_folder created is no longer new. A server must not
// let a client write it.
const LabelFolders = "folders"

func (r *rootSet) addedDirs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.added
}

func (r *rootSet) setAdded(dirs []string) {
	r.mu.Lock()
	r.added = dirs
	r.mu.Unlock()
}

// persistFolders writes the added folders to the run. Before the session has a
// run it does nothing, and ensureRunLocked calls it again.
func (a *App) persistFolders(ctx context.Context) {
	runID := a.session.currentRunID()
	if a.session.store == nil || runID == "" || a.roots == nil {
		return
	}
	value := "" // an empty label is removed
	if added := a.roots.addedDirs(); len(added) > 0 {
		body, err := json.Marshal(added)
		if err != nil {
			return
		}
		value = string(body)
	}
	_, err := a.session.store.SetRunLabels(context.WithoutCancel(ctx), agent.SetRunLabelsRequest{
		RunID: runID, Labels: map[string]string{LabelFolders: value},
	})
	if err != nil {
		a.emit(HostEvent{Kind: HostSessionWarn, Err: "this session's added folders weren't saved: " + err.Error()})
	}
}

// restoreFolders makes the added folders the ones in label, which came from
// the run being resumed. Folders the previous run added are taken away. One
// that is gone from the disk is skipped with a warning, since the agent or the
// user may have removed a finished checkout.
func (a *App) restoreFolders(ctx context.Context, label string) {
	if a.roots == nil {
		return
	}
	var want []string
	if label != "" {
		if err := json.Unmarshal([]byte(label), &want); err != nil {
			a.emit(HostEvent{Kind: HostSessionWarn, Err: "this session's added folders can't be read: " + err.Error()})
			return
		}
	}
	a.roots.change.Lock()
	defer a.roots.change.Unlock()
	had := a.roots.addedDirs()
	if slices.Equal(had, want) {
		return
	}
	keep := a.roots.dirs()
	for _, dir := range had {
		if slices.Contains(want, dir) {
			continue
		}
		for i := len(a.extensions) - 1; i >= 0; i-- {
			if ra, ok := a.extensions[i].(RootAdder); ok {
				if err := ra.RemoveRoot(dir); err != nil {
					a.emit(HostEvent{Kind: HostSessionWarn, Err: err.Error()})
				}
			}
		}
		keep = slices.DeleteFunc(keep, func(d string) bool { return d == dir })
	}
	a.roots.setAdded(slices.DeleteFunc(slices.Clone(had), func(d string) bool { return !slices.Contains(want, d) }))
	if len(keep) != len(a.roots.dirs()) {
		if err := a.SetRoots(ctx, keep...); err != nil && a.log != nil {
			a.log.Warn("host: some servers missed the roots change", "err", err)
		}
	}
	for _, dir := range want {
		if a.roots.limited {
			real, err := filepath.EvalSymlinks(dir)
			if err == nil && real != dir {
				a.emit(HostEvent{Kind: HostSessionWarn, Err: fmt.Sprintf("folder %s now links to %s, so this session no longer has it", dir, real)})
				continue
			}
			if allowed := a.roots.allowedDirs(); err == nil && !insideAny(allowed, dir) {
				a.roots.setAllowed(append(slices.Clip(allowed), dir))
			}
		}
		if err := a.widenLocked(ctx, dir); err != nil {
			a.emit(HostEvent{Kind: HostSessionWarn, Err: "this session no longer has a folder: " + err.Error()})
		}
	}
}
