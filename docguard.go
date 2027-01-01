package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/panyam/mcpkit/core"
)

// ErrDocMoved is what an edit tool behind a DocGuard returns, wrapped or not,
// when the document is no longer at the version in the call. The tool must
// not have changed anything.
var ErrDocMoved = errors.New("agent: the document is at another version")

// ErrUnknownDocVersion is what SharedDoc.ChangesSince returns, wrapped or
// not, for a version it never gave out or no longer has the changes for.
var ErrUnknownDocVersion = errors.New("agent: unknown document version")

// DocAuthorAgent is the DocChange.By of the agent's own changes, unless
// DocGuardConfig.Author sets another.
const DocAuthorAgent = "agent"

// DocChange is one change to a shared document.
type DocChange struct {
	// By is who made the change, such as "user". The guard ignores changes
	// by DocGuardConfig.Author.
	By string
	// Touched holds a key for each thing the change touched. A key is a
	// dotted path, such as "save.label". "save" covers everything under it,
	// so it conflicts with "save.label", and "save.label" doesn't conflict
	// with "save.place".
	Touched []string
	// Text tells the model what changed, in one line, such as
	// `set save.label to "Go"`.
	Text string
	// AfterRequest says the change came after the user's latest request to
	// the agent. Suppose the user asks for a label "Work email", and types
	// "Email address" into it while the agent works. The model sees only that
	// its edit was held, and that the user asked for it. So it sends the edit
	// again. With AfterRequest the guard tells it that the change is newer
	// than the request, and wins. Leave it false when you can't tell.
	AfterRequest bool
}

// SharedDoc is a document that the agent and somebody else both edit. It must
// be safe for concurrent use.
type SharedDoc interface {
	// ChangesSince returns the document's current version and every change
	// made after version, oldest first. The two must match, so read them
	// under one lock. It returns ErrUnknownDocVersion when it can't tell.
	//
	// A version must be hard to guess. Suppose versions count 7, 8, 9. A
	// model at 7 makes an edit, guesses that the document is now at 8, and
	// never learns that 8 was the user's change.
	//
	// Keeping the changes is up to the document. One that loses them, in a
	// restart or to save space, returns ErrUnknownDocVersion for the old
	// versions. The model then has to read the document again, and nothing is
	// overwritten.
	ChangesSince(ctx context.Context, version string) (current string, changes []DocChange, err error)
}

// DocGuardConfig configures NewDocGuard. Doc and Touches are required.
type DocGuardConfig struct {
	Doc SharedDoc
	// Touches returns the keys a call would touch, as in DocChange.Touched,
	// and whether the call is an edit at all. Other calls pass through. An
	// edit that removes something should list what is inside it too, as the
	// document is now. The guard calls Touches again on each try.
	Touches func(tool string, args map[string]any) (keys []string, edit bool)
	// VersionArg is the argument that holds the version the model last saw.
	// Empty means "base_version". Each edit tool must declare it.
	VersionArg string
	// Author is the DocChange.By of this agent's own changes. Empty means
	// DocAuthorAgent.
	Author string
}

// maxDocTries caps how often the guard sends one edit to a document that
// keeps moving.
const maxDocTries = 5

// DocGuard keeps an agent's edits from overwriting changes it hasn't seen
// (#612). Picture a user who drags a button while the agent is about to move
// the same button. The agent's edit names the version it last saw, and the
// guard looks at what others changed since then:
//
//   - Nothing: the edit runs.
//   - Something the edit doesn't touch: the edit runs on the current version,
//     and its result lists those changes.
//   - Something the edit touches: the edit doesn't run, and the model reads
//     what changed. That answer is a FreeResult, so it can cost no step.
//
// Every answer to an edit gives the document's new version, and always with
// the changes that led to it. So a model never holds a version whose changes
// it wasn't told about.
//
// The guard wraps a ToolSource rather than being a ToolMiddleware, because
// middleware runs before the permission gate. A user can change the document
// while an approval prompt is open, and only a check after the prompt sees
// that.
//
// The tool has the last word. The guard sets the call's version argument to
// the version it checked, and the tool returns ErrDocMoved when the document
// has moved since. The guard then checks again.
//
// Edits through one guard run one at a time. Otherwise the calls of one reply
// would keep moving the document under each other.
//
// The guard can't stop a model that read about a change and still undoes it,
// since the user may have asked for that. DocChange.AfterRequest lets it tell
// the model when the user can't have.
type DocGuard struct {
	src ToolSource
	cfg DocGuardConfig
	// mu is held while an edit is checked and run.
	mu sync.Mutex
}

// NewDocGuard puts a guard around src. It panics without a Doc or a Touches.
func NewDocGuard(src ToolSource, cfg DocGuardConfig) *DocGuard {
	if cfg.Doc == nil || cfg.Touches == nil {
		panic("agent: NewDocGuard needs a Doc and a Touches func")
	}
	if cfg.VersionArg == "" {
		cfg.VersionArg = "base_version"
	}
	if cfg.Author == "" {
		cfg.Author = DocAuthorAgent
	}
	return &DocGuard{src: src, cfg: cfg}
}

// Tools implements ToolSource. It lists the wrapped source's tools unchanged.
func (g *DocGuard) Tools(ctx context.Context) ([]core.ToolDef, error) { return g.src.Tools(ctx) }

// Call implements ToolSource.
func (g *DocGuard) Call(ctx context.Context, name string, args map[string]any) (*core.ToolResult, error) {
	if _, edit := g.cfg.Touches(name, args); !edit {
		return g.src.Call(ctx, name, args)
	}
	base, _ := args[g.cfg.VersionArg].(string)
	if base == "" {
		return nil, docHeld(fmt.Sprintf("Not done. %s is missing. Send the version you last saw, or read the document again to get it.", g.cfg.VersionArg))
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for range maxDocTries {
		current, unseen, err := g.unseen(ctx, base)
		if errors.Is(err, ErrUnknownDocVersion) {
			return nil, docHeld(fmt.Sprintf("Not done. There is no version %q to edit from. Read the document again.", base))
		}
		if err != nil {
			return nil, err
		}
		// Touches may look at the document, so it runs after the version is
		// read. If the document moves in between, the tool refuses.
		keys, _ := g.cfg.Touches(name, args)
		var clash, other []DocChange
		for _, c := range unseen {
			if touchesAny(c.Touched, keys) {
				clash = append(clash, c)
			} else {
				other = append(other, c)
			}
		}
		if len(clash) > 0 {
			text := "Not done. What this edit changes was changed after you last looked:" + listChanges(clash)
			if len(other) > 0 {
				text += "\nThese changed too:" + listChanges(other)
			}
			advice := "If the user's latest request still asks for this edit, send it again. Otherwise keep those changes."
			if slices.ContainsFunc(clash, func(c DocChange) bool { return c.AfterRequest }) {
				advice = "This was changed after the user's request, so the change wins over the request. Leave it as it is, don't send this edit again, and tell the user what you left alone."
			}
			return nil, docHeld(text + "\n" + advice + "\nversion: " + current)
		}
		at := maps.Clone(args)
		at[g.cfg.VersionArg] = current
		res, err := g.src.Call(ctx, name, at)
		if errors.Is(err, ErrDocMoved) {
			continue
		}
		if err != nil || res == nil {
			return res, err
		}
		// The user may have made another change since the write. Reading from
		// base again gets every change that goes with the version.
		current, unseen, err = g.unseen(ctx, base)
		if err != nil {
			return nil, fmt.Errorf("agent: %s ran, and the document's version couldn't be read after it: %w", name, err)
		}
		note := "version: " + current
		if len(unseen) > 0 {
			note = "Others changed this since you last looked:" + listChanges(unseen) + "\n" + note
		}
		out := *res
		out.Content = append(slices.Clip(res.Content), core.Content{Type: "text", Text: note})
		return &out, nil
	}
	return nil, docHeld("Not done. The document kept changing. Read it again, then retry.")
}

// StepStage tells the model what others changed, before its next call (#614).
// Suppose a user adds a button while the agent works on the same section.
// Without the stage, the agent learns of it only when Call holds back an edit
// or lists the change in an edit's result. An agent with nothing left to edit
// never learns of it.
//
// The note lists the changes and gives the document's new version, so an edit
// that follows it isn't held for a change the model read about. It adds
// nothing when there is nothing new. It is a session message, as a host's
// events are, so later turns see it too. A change makes no model call by
// itself, and one made between turns waits for the next turn.
//
// The stage takes the version the model last saw from the messages: from this
// source's tool results, and from its own notes. So it keeps no state, and a
// turn that is rolled back takes its notes with it. A tool that reads the
// document must give the version on a line of its own, as "version: 7-K2QD",
// or in JSON as "version":"7-K2QD". Until the model has read a version, the
// stage is silent.
//
// The note is a system message with DocChange.Text in it. If people outside
// the session can edit the document, keep their words out of Text.
//
// The guard still has to wrap the tools. The user can change the document
// after the note and before the edit.
func (g *DocGuard) StepStage() StepStage {
	return StepStage{
		Name:  "agent.doc_changes",
		Scope: ScopeSession,
		Run: func(ctx context.Context, _ StepInfo, v StepView) (StepView, error) {
			if note := g.note(ctx, v.Messages); note != "" {
				v.Messages = append(slices.Clip(v.Messages), Message{Role: RoleSystem, Text: note})
			}
			return v, nil
		},
	}
}

const (
	docNote     = "The document was changed since you last looked:"
	docLostNote = "The document may have changed since you last looked, and there is no record of how. Read it again before you edit it."
)

// note is what to tell the model before its next call, or "".
func (g *DocGuard) note(ctx context.Context, msgs []Message) string {
	var current string
	var unseen []DocChange
	known := false
	versions := g.lastVersions(ctx, msgs)
	for _, v := range versions {
		now, changes, err := g.unseen(ctx, v)
		switch {
		case errors.Is(err, ErrUnknownDocVersion):
		case err != nil:
			// The document can't be read right now. An edit would get the
			// same error, and the model would see it there.
			return ""
		case !known || len(changes) < len(unseen):
			current, unseen, known = now, changes, true
		}
	}
	switch {
	case len(versions) == 0:
		return ""
	case !known:
		return docLostNote
	case len(unseen) == 0:
		return ""
	}
	var b strings.Builder
	b.WriteString(docNote)
	for _, c := range unseen {
		fmt.Fprintf(&b, "\n- %s: %s", c.By, c.Text)
		if c.AfterRequest {
			b.WriteString(" (after the user's request, so it wins over the request)")
		}
	}
	return b.String() + "\nversion: " + current
}

// docVersion finds a version on a line of its own or in JSON. In JSON, a
// quote inside a text is escaped, so a text can't look like the field.
var docVersion = regexp.MustCompile(`(?m)(?:^version: |"version": ?")([^\s",}]+)`)

// lastVersions are the versions in the newest message that has any. Results
// of one reply's calls arrive together and in no useful order, so it takes
// the versions of all of them.
func (g *DocGuard) lastVersions(ctx context.Context, msgs []Message) []string {
	mine := g.callIDs(ctx, msgs)
	var out []string
	for _, m := range slices.Backward(msgs) {
		if len(out) > 0 && m.Role != RoleTool {
			break
		}
		if m.Role == RoleSystem && m.Text == docLostNote {
			break
		}
		result := m.Role == RoleTool && mine[m.ToolCallID]
		if !result && !(m.Role == RoleSystem && strings.HasPrefix(m.Text, docNote)) {
			continue
		}
		if all := docVersion.FindAllStringSubmatch(m.Text, -1); len(all) > 0 {
			out = append(out, all[len(all)-1][1])
		}
	}
	return out
}

// callIDs are the calls in msgs to this source's tools. Another tool's result
// may well have a version in it, such as a package's.
func (g *DocGuard) callIDs(ctx context.Context, msgs []Message) map[string]bool {
	defs, err := g.src.Tools(ctx)
	if err != nil {
		return nil
	}
	ids := map[string]bool{}
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			// A MultiSource offers a name that two sources share as id/name.
			name := c.Name[strings.LastIndex(c.Name, "/")+1:]
			if slices.ContainsFunc(defs, func(d core.ToolDef) bool { return d.Name == name || d.Name == c.Name }) {
				ids[c.ID] = true
			}
		}
	}
	return ids
}

// unseen is the current version, and what others changed after base.
func (g *DocGuard) unseen(ctx context.Context, base string) (string, []DocChange, error) {
	current, changes, err := g.cfg.Doc.ChangesSince(ctx, base)
	var out []DocChange
	for _, c := range changes {
		if c.By != g.cfg.Author {
			out = append(out, c)
		}
	}
	return current, out, err
}

func docHeld(text string) error {
	return &FreeResultError{Text: text, Reason: "the edit was based on an old version"}
}

func listChanges(changes []DocChange) string {
	var b strings.Builder
	for _, c := range changes {
		fmt.Fprintf(&b, "\n- %s: %s", c.By, c.Text)
	}
	return b.String()
}

// touchesAny reports whether a key in a is the same as a key in b, or covers
// it, or is covered by it.
func touchesAny(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || strings.HasPrefix(x, y+".") || strings.HasPrefix(y, x+".") {
				return true
			}
		}
	}
	return false
}
