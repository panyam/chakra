package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
)

// appKeys centralizes the surface-level key bindings. The models act on these
// keys before they hand the event to the textarea. The one-line help bar, the
// notebook status hints, the `?` full-help view, and the /keys cheatsheet all
// render from these bindings, so the documented keys can never drift from the
// handled keys (issue 1063 C2). The inline surface matches events against these
// bindings directly (key.Matches), so they are the single source of truth for
// both behavior and help.
type appKeys struct {
	Send     key.Binding
	Newline  key.Binding
	Complete key.Binding
	History  key.Binding
	Help     key.Binding
	Raw      key.Binding
	Quit     key.Binding
	// Stop ends the running turn, from any client. The TUI also takes esc, and
	// the notebook can't, since esc changes its mode.
	Stop key.Binding

	// notebook NAV mode
	Select key.Binding
	Fold   key.Binding
	Ends   key.Binding
	Insert key.Binding
	Nav    key.Binding
	Scroll key.Binding
}

func newAppKeys() appKeys {
	return appKeys{
		Send:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "send")),
		Newline:  key.NewBinding(key.WithKeys("ctrl+j"), key.WithHelp("ctrl+j", "newline")),
		Complete: key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "complete")),
		History:  key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑↓", "history")),
		Help:     key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Raw:      key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o", "raw markdown")),
		Quit:     key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		Stop:     stopBinding(defaultStopKey),

		Select: key.NewBinding(key.WithKeys("up", "down", "k", "j"), key.WithHelp("↑↓/jk", "select")),
		Fold:   key.NewBinding(key.WithKeys(" ", "enter"), key.WithHelp("space", "fold / open")),
		Ends:   key.NewBinding(key.WithKeys("g", "G"), key.WithHelp("g/G", "ends")),
		Insert: key.NewBinding(key.WithKeys("esc", "i"), key.WithHelp("esc/i", "type")),
		Nav:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "select cells")),
		Scroll: key.NewBinding(key.WithKeys("pgup", "pgdown"), key.WithHelp("pgup/dn", "scroll")),
	}
}

// defaultStopKey is --stop-key's default. The input doesn't use it.
const defaultStopKey = "ctrl+x"

func stopBinding(keys ...string) key.Binding {
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(strings.Join(keys, "/"), "stop the turn"))
}

// stopKeyName is a key that can't be typed into a message.
var stopKeyName = regexp.MustCompile(`^(ctrl\+[a-z\\\]^_]|alt\+[a-z0-9]|f([1-9]|1[0-9]|20))$`)

// checkStopKey refuses a --stop-key that could never fire, or that agentchat or
// the input already uses.
func checkStopKey(name string) error {
	if !stopKeyName.MatchString(name) || name == "ctrl+i" || name == "ctrl+m" {
		return fmt.Errorf("agentchat: --stop-key %q isn't a key it can use. Give one such as ctrl+x, alt+s or f2", name)
	}
	k := newAppKeys()
	in := newPromptArea().KeyMap
	for _, b := range []key.Binding{k.Send, k.Newline, k.Complete, k.History, k.Raw, k.Quit,
		in.CharacterForward, in.CharacterBackward, in.WordForward, in.WordBackward, in.LineNext, in.LinePrevious,
		in.LineStart, in.LineEnd, in.DeleteCharacterForward, in.DeleteCharacterBackward, in.DeleteWordForward,
		in.DeleteWordBackward, in.DeleteAfterCursor, in.DeleteBeforeCursor, in.Paste, in.InputBegin, in.InputEnd,
		in.TransposeCharacterBackward, in.CapitalizeWordForward, in.LowercaseWordForward, in.UppercaseWordForward} {
		if slices.Contains(b.Keys(), name) {
			return fmt.Errorf("agentchat: --stop-key %s already does something else in the input", name)
		}
	}
	return nil
}

// stops reports whether msg ends the running turn. A stop key always does. Esc
// first closes the dialog or declines the request that is open.
func (k appKeys) stops(msg tea.KeyMsg, turn string, open bool) bool {
	return turn != "" && key.Matches(msg, k.Stop) && (msg.Type != tea.KeyEsc || !open)
}

// runningBar is the one-line help while a turn runs.
func (k appKeys) runningBar() []key.Binding {
	return []key.Binding{k.Stop, k.Send, k.Help, k.Quit}
}

// insertBar is the one-line help shown while typing (inline surface + notebook
// INS mode); navBar is the notebook NAV mode line.
func (k appKeys) insertBar() []key.Binding {
	return []key.Binding{k.Send, k.Complete, k.History, k.Help, k.Quit}
}

func (k appKeys) navBar() []key.Binding {
	return []key.Binding{k.Select, k.Fold, k.Ends, k.Raw, k.Insert, k.Help}
}

// fullHelp groups every surface binding for the `?` view.
func (k appKeys) fullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Send, k.Newline, k.Complete},
		{k.History, k.Raw, k.Help, k.Quit, k.Stop},
		{k.Nav, k.Select, k.Fold, k.Ends, k.Insert, k.Scroll},
	}
}

// renderKeyHelp is the /keys cheatsheet. It generates the surface-keys section
// from the bindings above, so that section never drifts. The bubbles textarea
// owns the readline keys in the prompt-editing section. The textarea does not
// carry descriptions for them, so they are hand-written here.
func renderKeyHelp(keys appKeys) string {
	var b strings.Builder
	b.WriteString("Surface keys:\n")
	for _, grp := range keys.fullHelp() {
		for _, bnd := range grp {
			h := bnd.Help()
			b.WriteString("  " + padRight(h.Key, 12) + h.Desc + "\n")
		}
	}
	b.WriteString("\nPrompt editing (readline):\n")
	b.WriteString(strings.Join([]string{
		"  ← / →       char back / forward",
		"  ↑ / ↓       recall history on a single-line prompt; move line to line in a multi-line prompt",
		"  ctrl+← / →  word back / forward",
		"  ctrl+a / e  start / end of line   (also Home / End)",
		"  ctrl+w      delete previous word",
		"  ctrl+k / u  delete to end / start of line",
		"  ctrl+j      insert a newline (also shift+enter / alt+enter)",
		"  With Option-as-Meta on: alt+←/→ or alt+b/f word nav, alt+d delete-word-forward.",
	}, "\n"))
	b.WriteString("\n\nNotebook modes (--ui notebook):\n")
	b.WriteString(strings.Join([]string{
		"  INS   typing (default). esc enters NAV.",
		"  NAV   cell selection. i or esc returns to INS; the NAV keys above",
		"        (↑↓/jk select, space fold, g/G ends, pgup/dn scroll) act only here.",
		"  The inline surface (--ui tui) has no modes; it is always in INS.",
	}, "\n"))
	b.WriteString("\n\nctrl+o (raw markdown):\n")
	b.WriteString(strings.Join([]string{
		"  notebook  toggles the whole transcript between rich (glamour) and raw",
		"            markdown, in place — for copying source, not rendered text.",
		"  inline    dumps the last assistant reply as raw markdown to scrollback",
		"            (committed output can't be re-rendered); use --ui notebook for",
		"            the in-place whole-session toggle.",
	}, "\n"))
	return b.String()
}

func padRight(s string, n int) string {
	if len([]rune(s)) >= n {
		return s + " "
	}
	return s + strings.Repeat(" ", n-len([]rune(s)))
}
