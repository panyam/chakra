package agent

import (
	"fmt"
	"strings"

	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

// WithFileInputs lets the model hand a server a file by its path (SEP-2356).
// A server marks a file argument with x-mcp-file and expects the file's
// contents as a data URI. A model can't write that, so Tools shows the
// argument as a path instead, and Call reads the file and sends the data
// URI in its place.
//
// resolve turns the path the model wrote into the file to read, or refuses
// it with an error the model sees. A host uses it to keep reads inside its
// workspace roots. The client must also declare the capability
// (client.WithFileInputs), or the server removes x-mcp-file and Tools finds
// nothing to rewrite.
//
// The file's type and size are checked against the server's descriptor
// before the call. A file that fails, or a path resolve refuses, comes back
// as an IsError result and the server is not called.
func WithFileInputs(resolve func(path string) (string, error)) ClientSourceOption {
	return func(s *ClientSource) { s.files = &fileInputs{resolve: resolve} }
}

type fileInputs struct {
	resolve func(path string) (string, error)
}

// rewriteFileArgs returns tools with each file argument shown as a path,
// and the descriptors by tool name for Call.
func rewriteFileArgs(tools []core.ToolDef) ([]core.ToolDef, map[string]map[string]core.FileInputDescriptor) {
	byTool := map[string]map[string]core.FileInputDescriptor{}
	for i, t := range tools {
		descs := client.FileInputsFromTool(t)
		if len(descs) == 0 {
			continue
		}
		byTool[t.Name] = descs
		schema := t.InputSchema.(map[string]any)
		props := schema["properties"].(map[string]any)
		newProps := make(map[string]any, len(props))
		for k, v := range props {
			newProps[k] = v
		}
		for key, d := range descs {
			if name, ok := strings.CutSuffix(key, "[]"); ok {
				newProps[name] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": pathHelp(d, "Paths of files")}
				continue
			}
			newProps[key] = map[string]any{"type": "string", "description": pathHelp(d, "Path of a file")}
		}
		newSchema := make(map[string]any, len(schema))
		for k, v := range schema {
			newSchema[k] = v
		}
		newSchema["properties"] = newProps
		tools[i].InputSchema = newSchema
	}
	return tools, byTool
}

func pathHelp(d core.FileInputDescriptor, what string) string {
	help := what + " in your workspace. The host reads it and sends its contents."
	if len(d.Accept) > 0 {
		help += " Accepts " + strings.Join(d.Accept, ", ") + "."
	}
	if d.MaxSize != nil {
		help += " Up to " + humanSize(*d.MaxSize) + "."
	}
	return help
}

// fileArgs returns args with each file path replaced by its data URI. The
// error names the argument and says why, for the model to read.
func (f *fileInputs) fileArgs(args map[string]any, descs map[string]core.FileInputDescriptor) (map[string]any, error) {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	for key, d := range descs {
		name, many := strings.CutSuffix(key, "[]")
		v, ok := args[name]
		if !ok {
			continue
		}
		if !many {
			uri, err := f.dataURI(name, v, &d)
			if err != nil {
				return nil, err
			}
			out[name] = uri
			continue
		}
		list, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("argument %s takes a list of file paths", name)
		}
		uris := make([]any, len(list))
		for i, p := range list {
			uri, err := f.dataURI(name, p, &d)
			if err != nil {
				return nil, err
			}
			uris[i] = uri
		}
		out[name] = uris
	}
	return out, nil
}

func (f *fileInputs) dataURI(arg string, v any, d *core.FileInputDescriptor) (string, error) {
	p, ok := v.(string)
	if !ok || p == "" {
		return "", fmt.Errorf("argument %s takes a file path", arg)
	}
	path, err := f.resolve(p)
	if err != nil {
		return "", fmt.Errorf("argument %s: %w", arg, err)
	}
	uri, err := client.PrepareFileArg(path, d)
	if err != nil {
		return "", fmt.Errorf("argument %s: %w", arg, err)
	}
	return uri, nil
}
