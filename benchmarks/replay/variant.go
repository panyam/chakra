package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/ext/files"
	"github.com/panyam/mcpkit/core"
)

// variant is one change to a saved request. The fields apply in this order.
type variant struct {
	Name string `json:"name"`
	// EditTools offers the edit tools a connection with these editTools gets.
	EditTools []string `json:"editTools,omitempty"`
	// Without drops tools by name.
	Without []string `json:"without,omitempty"`
	// Rename gives a tool's argument keys other names, as in
	// {"edit_file": {"from": "first_line"}}. It changes the schema, each `key`
	// in backquotes in the descriptions, and the calls already in the history.
	// A replayed call gets the real names back before it is graded.
	Rename map[string]map[string]string `json:"rename,omitempty"`
	// Tools changes a tool's definition by name. Each value is a JSON merge
	// patch (RFC 7386) over {description, inputSchema}.
	Tools map[string]json.RawMessage `json:"tools,omitempty"`
	// Instructions is added at the end of the system prompt.
	Instructions string `json:"instructions,omitempty"`
}

// unchanged is the variant every other one is compared with.
const unchanged = "unchanged"

func readVariants(b []byte) ([]variant, error) {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var vs []variant
	if err := dec.Decode(&vs); err != nil {
		return nil, err
	}
	seen := map[string]bool{unchanged: true}
	for _, v := range vs {
		if v.Name == "" || seen[v.Name] {
			return nil, fmt.Errorf("variant %q: each one needs a name of its own, other than %q", v.Name, unchanged)
		}
		seen[v.Name] = true
	}
	return append([]variant{{Name: unchanged}}, vs...), nil
}

// apply returns req with v's changes, and leaves req as it is.
func (v variant) apply(req agent.ProviderRequest) (agent.ProviderRequest, error) {
	req.Tools = slices.Clone(req.Tools)
	var err error
	if v.EditTools != nil {
		if req.Tools, err = withEditTools(req.Tools, v.EditTools); err != nil {
			return req, err
		}
	}
	for _, name := range v.Without {
		n := len(req.Tools)
		if req.Tools = slices.DeleteFunc(req.Tools, func(d core.ToolDef) bool { return d.Name == name }); len(req.Tools) == n {
			return req, fmt.Errorf("without: the request offers no %s", name)
		}
	}
	for name, keys := range v.Rename {
		d := find(req.Tools, name)
		if d == nil {
			return req, fmt.Errorf("rename: the request offers no %s", name)
		}
		if err := renameDef(d, keys); err != nil {
			return req, fmt.Errorf("rename %s: %w", name, err)
		}
	}
	if len(v.Rename) > 0 {
		if req.Messages, err = renameCalls(req.Messages, v.Rename); err != nil {
			return req, err
		}
	}
	for name, patch := range v.Tools {
		d := find(req.Tools, name)
		if d == nil {
			return req, fmt.Errorf("tools: the request offers no %s", name)
		}
		if err := patchDef(d, patch); err != nil {
			return req, fmt.Errorf("tools %s: %w", name, err)
		}
	}
	if v.Instructions != "" {
		req.Instructions = strings.TrimRight(req.Instructions, "\n") + "\n\n" + v.Instructions
	}
	return req, nil
}

func find(tools []core.ToolDef, name string) *core.ToolDef {
	if i := slices.IndexFunc(tools, func(d core.ToolDef) bool { return d.Name == name }); i >= 0 {
		return &tools[i]
	}
	return nil
}

// withEditTools puts the edit tools that want offers where the request has
// its own.
func withEditTools(tools []core.ToolDef, want []string) ([]core.ToolDef, error) {
	dir, err := os.MkdirTemp("", "replay-defs-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src, err := files.NewSource(files.Config{Roots: []string{dir}, EditTools: want})
	if err != nil {
		return nil, err
	}
	defer src.Close()
	listed, err := src.Tools(context.Background())
	if err != nil {
		return nil, err
	}
	isEdit := func(d core.ToolDef) bool { return d.Name == "edit_file" || d.Name == files.PatchTool }
	at := slices.IndexFunc(tools, isEdit)
	if at < 0 {
		return nil, errors.New("editTools: the request offers no edit tool")
	}
	rest := slices.DeleteFunc(tools, isEdit)
	defs := slices.DeleteFunc(slices.Clone(listed), func(d core.ToolDef) bool { return !isEdit(d) })
	return slices.Insert(rest, at, defs...), nil
}

// renameDef changes the property names in d's schema, wherever they are.
func renameDef(d *core.ToolDef, keys map[string]string) error {
	schema, err := generic(d.InputSchema)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case map[string]any:
			for k, v := range x {
				x[k] = walk(v)
			}
			if props, ok := x["properties"].(map[string]any); ok {
				for from, to := range keys {
					if p, ok := props[from]; ok {
						delete(props, from)
						props[to], done[from] = p, true
					}
				}
			}
			if req, ok := x["required"].([]any); ok {
				for i, r := range req {
					if to, ok := keys[fmt.Sprint(r)]; ok {
						req[i] = to
					}
				}
			}
			if s, ok := x["description"].(string); ok {
				x["description"] = renameText(s, keys)
			}
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		}
		return x
	}
	d.InputSchema = walk(schema)
	d.Description = renameText(d.Description, keys)
	for from := range keys {
		if !done[from] {
			return fmt.Errorf("the schema has no property %q", from)
		}
	}
	return nil
}

func renameText(s string, keys map[string]string) string {
	for from, to := range keys {
		s = strings.ReplaceAll(s, "`"+from+"`", "`"+to+"`")
	}
	return s
}

func renameCalls(msgs []agent.Message, rename map[string]map[string]string) ([]agent.Message, error) {
	msgs = slices.Clone(msgs)
	for i, m := range msgs {
		msgs[i].ToolCalls = slices.Clone(m.ToolCalls)
		for j, c := range m.ToolCalls {
			keys, ok := rename[c.Name]
			if !ok {
				continue
			}
			renamed, err := renameArgs(c, keys)
			if err != nil {
				return nil, fmt.Errorf("message %d: %w", i, err)
			}
			msgs[i].ToolCalls[j] = renamed
		}
	}
	return msgs, nil
}

// renameArgs changes the keys in c's arguments, wherever they are.
func renameArgs(c agent.ToolCall, keys map[string]string) (agent.ToolCall, error) {
	args, err := generic(c.Args)
	if err != nil {
		return c, err
	}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, v := range x {
				if to, ok := keys[k]; ok {
					k = to
				}
				out[k] = walk(v)
			}
			return out
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		}
		return x
	}
	c.Args, err = core.MarshalRawJSON(walk(args))
	return c, err
}

// restore gives a replayed call the argument names the tool really has.
func (v variant) restore(c agent.ToolCall) agent.ToolCall {
	back := map[string]string{}
	for from, to := range v.Rename[c.Name] {
		back[to] = from
	}
	if len(back) == 0 {
		return c
	}
	if r, err := renameArgs(c, back); err == nil {
		return r
	}
	return c
}

// patchDef merges patch into d's description and inputSchema.
func patchDef(d *core.ToolDef, patch json.RawMessage) error {
	p, err := generic(patch)
	if err != nil {
		return err
	}
	obj, ok := p.(map[string]any)
	if !ok {
		return errors.New("want an object with description, inputSchema or both")
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		switch k {
		case "description":
			s, ok := obj[k].(string)
			if !ok {
				return errors.New("description is not a string")
			}
			d.Description = s
		case "inputSchema":
			schema, err := generic(d.InputSchema)
			if err != nil {
				return err
			}
			d.InputSchema = merge(schema, obj[k])
		default:
			return fmt.Errorf("can't change %q, only description and inputSchema", k)
		}
	}
	return nil
}

func merge(into, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out, ok := into.(map[string]any)
	if !ok {
		out = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = merge(out[k], v)
		}
	}
	return out
}

// generic is v decoded into maps and slices that nothing else holds.
func generic(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(b, &out)
	return out, err
}
