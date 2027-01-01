package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// readTree is the tool that shows the model the screen.
const readTree = "read_tree"

// docTools are read_tree and one tool per edit, over d. A guard keeps the
// agent's edits from overwriting what the user changed since the agent looked.
func docTools(d *doc) (agent.ToolSource, error) {
	src, err := rawTools(d)
	if err != nil {
		return nil, err
	}
	return agent.NewDocGuard(src, agent.DocGuardConfig{Doc: d, Touches: func(tool string, args map[string]any) ([]string, bool) {
		if tool == readTree {
			return nil, false
		}
		// Arguments that don't fit touch nothing, and the tool refuses them.
		e, err := toEdit(tool, args)
		if err != nil {
			return nil, true
		}
		return d.touches(e), true
	}}), nil
}

func rawTools(d *doc) (*agent.FuncSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, readTree, "Read the screen: every component's id, type, props and children, as JSON, with the screen's version.",
		func(context.Context, struct{}) (string, error) {
			root, version := d.read()
			raw, err := json.Marshal(map[string]any{"version": version, "screen": root})
			return string(raw), err
		}, agent.ReadOnly())
	if err != nil {
		return nil, err
	}
	id := text("the component's id, from read_tree")
	parent := text("the id of the component to put it in")
	after := text("the id of the sibling to put it after, or \"" + front + "\" for the front; leave it out for the end")
	for _, def := range []core.ToolDef{
		editTool(opAdd, "Add a component. The catalog lists the types and their props.", map[string]any{
			"id":     text("a new, unique id, such as save-button"),
			"type":   map[string]any{"type": "string", "enum": addable()},
			"props":  map[string]any{"type": "object", "description": "the component's props, from the catalog"},
			"parent": parent, "after": after,
		}, "id", "type", "parent"),
		editTool(opMove, "Move a component, with everything in it.", map[string]any{
			"id": id, "parent": parent, "after": after,
		}, "id", "parent"),
		editTool(opSet, "Set one prop of a component.", map[string]any{
			"id": id, "prop": text("the prop's name, from the catalog"),
			"value": map[string]any{"description": "text, true or false, or a list of texts, as the catalog says"},
		}, "id", "prop", "value"),
		editTool(opRemove, "Remove a component, with everything in it.", map[string]any{"id": id}, "id"),
	} {
		err := src.AddToolFunc(def, func(_ context.Context, args map[string]any) (*core.ToolResult, error) {
			e, err := toEdit(def.Name, args)
			if err == nil {
				err = d.apply(agent.DocAuthorAgent, e)
			}
			if errors.Is(err, agent.ErrDocMoved) {
				return nil, err
			}
			if err != nil {
				return &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: err.Error()}}}, nil
			}
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: "done: " + e.String()}}}, nil
		})
		if err != nil {
			return nil, err
		}
	}
	return src, nil
}

func text(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func editTool(name, description string, props map[string]any, required ...string) core.ToolDef {
	props["base_version"] = text("the version you last saw, from read_tree or from your last edit")
	required = append(required, "base_version")
	return core.ToolDef{Name: name, Description: description, InputSchema: map[string]any{
		"type": "object", "properties": props, "required": required, "additionalProperties": false,
	}}
}

// toEdit reads the arguments of a call to an edit tool.
func toEdit(tool string, args map[string]any) (edit, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return edit{}, err
	}
	var e edit
	if err := json.Unmarshal(raw, &e); err != nil {
		return edit{}, fmt.Errorf("these arguments don't fit %s: %w", tool, err)
	}
	e.Op = tool
	return e, nil
}
