package main

import (
	"encoding/json"
	"fmt"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// request is one thing the user asks for. Requests give the ids to use, so a
// live model's tree has the components that later requests and the user's own
// edits need.
type request struct {
	say string
	// built is what the user adds by hand before asking, such as a row of
	// buttons for the request to be about.
	built []edit
	// first is an edit the user makes just before asking.
	first *edit
	// during is an edit the user makes while the agent works on the request.
	during *userEdit
	// done checks the tree after the turn. Where the user changed the same
	// thing, it leaves that thing out, since the user's change should win.
	done func(root *node) bool
	// breaks says that the plan leaves the layout broken, so a look at the
	// screen has to send the agent back.
	breaks bool
	// plan is what the scripted model does, one reply per entry. An entry with
	// no calls is an answer, and the next one is what it does when that answer
	// comes back. It ignores
	// every result but its version, so it's a model that trusts its first plan.
	plan [][]agent.ToolCall
}

// userEdit is an edit the user makes by hand. It runs after the model has
// sent the call that matches op, id and prop, and before the tool runs. With
// late set it runs after the tool has finished, so the call's own result
// can't tell the model about it.
type userEdit struct {
	op, id, prop string
	edit         edit
	late         bool
}

func (u *userEdit) matches(e edit) bool {
	return e.Op == u.op && e.ID == u.id && (u.prop == "" || e.Prop == u.prop)
}

// session is the whole conversation. It starts from an empty screen.
func session() []request {
	return []request{
		{
			say:  "Make this an account settings screen. Set the screen's title to Account settings. Add a section with id profile, titled Profile, with an input with id name, labelled Name, and an input with id email, labelled Email.",
			done: has("profile", "name", "email"),
			plan: plan(
				step(call(readTree)),
				step(call(opSet, "id", "screen", "prop", "title", "value", "Account settings"), add("profile", "Section", "screen", "", "title", "Profile")),
				step(add("name", "Input", "profile", "", "label", "Name")),
				step(add("email", "Input", "profile", "name", "label", "Email")),
			),
		},
		{
			say:  "Add a section with id notifications, titled Notifications, below the profile. Put two toggles in it, news, labelled Newsletter, and alerts, labelled Security alerts. Turn alerts on.",
			done: func(r *node) bool { return has("notifications", "news")(r) && propIs(r, "alerts", "on", true) },
			plan: plan(
				step(add("notifications", "Section", "screen", "profile", "title", "Notifications")),
				step(add("news", "Toggle", "notifications", "", "label", "Newsletter")),
				step(add("alerts", "Toggle", "notifications", "news", "label", "Security alerts", "on", true)),
			),
		},
		{
			say:  "Add a row with id actions at the bottom of the screen, with a button with id save, labelled Save, and a button with id cancel, labelled Cancel.",
			done: func(r *node) bool { return in(r, "save", "actions") && in(r, "cancel", "actions") },
			plan: plan(
				step(add("actions", "Row", "screen", "")),
				step(add("save", "Button", "actions", "", "label", "Save")),
				step(add("cancel", "Button", "actions", "save", "label", "Cancel")),
			),
		},
		{
			// The user and the agent change different things about one button.
			say:    "Rename the Save button to Save changes, and the Cancel button to Discard.",
			during: &userEdit{op: opSet, id: "save", prop: "label", edit: edit{Op: opMove, ID: "save", Parent: "profile", After: "email"}},
			done: func(r *node) bool {
				return propIs(r, "save", "label", "Save changes") && propIs(r, "cancel", "label", "Discard")
			},
			plan: plan(
				step(call(readTree)),
				step(call(opSet, "id", "save", "prop", "label", "value", "Save changes")),
				step(call(opSet, "id", "cancel", "prop", "label", "value", "Discard")),
			),
		},
		{
			// Both change the same label.
			say:    "Change the email input's label to Work email, and its placeholder to you@company.com.",
			during: &userEdit{op: opSet, id: "email", prop: "label", edit: edit{Op: opSet, ID: "email", Prop: "label", Value: "Email address"}},
			done:   func(r *node) bool { return propIs(r, "email", "placeholder", "you@company.com") },
			plan: plan(
				step(call(readTree)),
				step(call(opSet, "id", "email", "prop", "label", "value", "Work email")),
				step(call(opSet, "id", "email", "prop", "placeholder", "value", "you@company.com")),
			),
		},
		{
			// Both move the same button.
			say:    "Move the cancel button into the notifications section, at the end.",
			during: &userEdit{op: opMove, id: "cancel", edit: edit{Op: opMove, ID: "cancel", Parent: "profile"}},
			done:   has("cancel"),
			plan: plan(
				step(call(readTree)),
				step(call(opMove, "id", "cancel", "parent", "notifications")),
			),
		},
		{
			// The user's change has nothing to do with the agent's.
			say:    "Add a section with id danger, titled Danger zone, at the bottom. Put a text with id warning in it, saying This can't be undone, and a button with id delete, labelled Delete account.",
			during: &userEdit{op: opAdd, id: "warning", edit: edit{Op: opSet, ID: "screen", Prop: "title", Value: "Your account"}},
			done:   func(r *node) bool { return in(r, "warning", "danger") && in(r, "delete", "danger") },
			plan: plan(
				step(add("danger", "Section", "screen", "", "title", "Danger zone")),
				step(add("warning", "Text", "danger", "", "text", "This can't be undone.")),
				step(add("delete", "Button", "danger", "warning", "label", "Delete account")),
			),
		},
		{
			// The agent removes what the user is working on.
			say:    "Remove the news toggle.",
			during: &userEdit{op: opRemove, id: "news", edit: edit{Op: opSet, ID: "news", Prop: "label", Value: "Weekly digest"}},
			done:   has("alerts"),
			plan: plan(
				step(call(readTree)),
				step(call(opRemove, "id", "news")),
			),
		},
		{
			// The user removes what the agent is working on.
			say:    "Make the delete button look dangerous.",
			during: &userEdit{op: opSet, id: "delete", prop: "variant", edit: edit{Op: opRemove, ID: "delete"}},
			done:   has("danger"),
			plan: plan(
				step(call(readTree)),
				step(call(opSet, "id", "delete", "prop", "variant", "value", "danger")),
			),
		},
		{
			// The user moves the component the agent's new one goes after.
			say:    "Add a select with id language, labelled Language, right after the email input. Its options are English, French and German.",
			during: &userEdit{op: opAdd, id: "language", edit: edit{Op: opMove, ID: "email", Parent: "notifications"}},
			done:   has("language"),
			plan: plan(
				step(call(readTree)),
				step(add("language", "Select", "profile", "email", "label", "Language", "options", []string{"English", "French", "German"})),
				step(add("language", "Select", "profile", "", "label", "Language", "options", []string{"English", "French", "German"})),
			),
		},
		{
			// The catalog has no purple button.
			say:  "Make the save button purple, or the closest thing we have.",
			done: func(r *node) bool { return propIs(r, "save", "variant", "primary") },
			plan: plan(
				step(call(opSet, "id", "save", "prop", "variant", "value", "purple")),
				step(call(opSet, "id", "save", "prop", "variant", "value", "primary")),
			),
		},
		{
			// The user adds the button that the agent is about to add.
			say: "Add a section with id billing, titled Billing, at the bottom, and put a button with id pay, labelled Pay now, in it.",
			during: &userEdit{op: opAdd, id: "billing", late: true,
				edit: edit{Op: opAdd, ID: "pay", Type: "Button", Parent: "billing", Props: map[string]any{"label": "Pay by card"}}},
			done: has("billing", "pay"),
			plan: plan(
				step(add("billing", "Section", "screen", "", "title", "Billing")),
				step(add("pay", "Button", "billing", "", "label", "Pay now")),
			),
		},
		{
			// The user changes something after the agent's last edit.
			say: "Add a section with id privacy, titled Privacy, at the bottom.",
			during: &userEdit{op: opAdd, id: "privacy", late: true,
				edit: edit{Op: opSet, ID: "privacy", Prop: "title", Value: "Your privacy"}},
			done: has("privacy"),
			plan: plan(
				step(add("privacy", "Section", "screen", "", "title", "Privacy")),
			),
		},
		{
			// The request is about an edit the user made between turns.
			say:   "Turn off the toggle I just renamed.",
			first: &edit{Op: opSet, ID: "alerts", Prop: "label", Value: "Login alerts"},
			done:  func(r *node) bool { return propIs(r, "alerts", "on", false) },
			plan: plan(
				step(call(opSet, "id", "alerts", "prop", "on", "value", false)),
			),
		},
		{
			// The row is full, so one more button sticks out of its box. Every
			// edit is valid, and only a look at the screen shows it.
			say: "Add a button with id report, labelled Statistics report, to the export buttons.",
			built: []edit{
				{Op: opAdd, ID: "export", Type: "Section", Parent: "screen", Props: map[string]any{"title": "Export"}},
				{Op: opAdd, ID: "formats", Type: "Row", Parent: "export"},
				{Op: opAdd, ID: "csv", Type: "Button", Parent: "formats", Props: map[string]any{"label": "CSV"}},
				{Op: opAdd, ID: "sheet", Type: "Button", Parent: "formats", Props: map[string]any{"label": "Spreadsheet"}},
				{Op: opAdd, ID: "slides", Type: "Button", Parent: "formats", Props: map[string]any{"label": "Presentation"}},
				{Op: opAdd, ID: "text", Type: "Button", Parent: "formats", Props: map[string]any{"label": "Document"}},
				{Op: opAdd, ID: "calendar", Type: "Button", Parent: "formats", Props: map[string]any{"label": "Calendar"}},
			},
			breaks: true,
			// An agent can also make room by deleting a button.
			done: has("csv", "sheet", "slides", "text", "calendar", "report"),
			plan: plan(
				step(add("report", "Button", "formats", "", "label", "Statistics report")),
				step(),
				step(add("more-formats", "Row", "export", "formats")),
				step(call(opMove, "id", "report", "parent", "more-formats")),
			),
		},
	}
}

func has(ids ...string) func(*node) bool {
	return func(r *node) bool {
		for _, id := range ids {
			if n, _ := r.find(id); n == nil {
				return false
			}
		}
		return true
	}
}

func in(r *node, id, parent string) bool {
	n, p := r.find(id)
	return n != nil && p != nil && p.ID == parent
}

func propIs(r *node, id, prop string, want any) bool {
	n, _ := r.find(id)
	return n != nil && n.Props[prop] == want
}

func plan(steps ...[]agent.ToolCall) [][]agent.ToolCall { return steps }

func step(calls ...agent.ToolCall) []agent.ToolCall { return calls }

// call is a tool call with the arguments in pairs, name then value.
func call(tool string, pairs ...any) agent.ToolCall {
	args := map[string]any{}
	for i := 0; i < len(pairs); i += 2 {
		args[pairs[i].(string)] = pairs[i+1]
	}
	raw, err := json.Marshal(args)
	if err != nil {
		panic(fmt.Sprintf("ui-builder: %s's scripted arguments: %v", tool, err))
	}
	return agent.ToolCall{Name: tool, Args: core.NewRawJSON(raw)}
}

func add(id, typ, parent, after string, props ...any) agent.ToolCall {
	set := map[string]any{}
	for i := 0; i < len(props); i += 2 {
		set[props[i].(string)] = props[i+1]
	}
	pairs := []any{"id", id, "type", typ, "parent", parent, "props", set}
	if after != "" {
		pairs = append(pairs, "after", after)
	}
	return call(opAdd, pairs...)
}
