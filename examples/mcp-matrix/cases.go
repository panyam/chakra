package matrix

import (
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// Cases is every case the matrix runs, in table order.
func Cases() []Case {
	return []Case{
		toolCallText(), toolResultImage(), toolResultLink(),
		elicitationMRTR(), taskBackground(), skillsLoad(), skillsListChanged(),
	}
}

type noArgs struct{}

// toolCallText is the baseline. A tool returns text, and the model reads it
// back. If this row fails for a model, every other row is moot for it.
func toolCallText() Case {
	return Case{
		Name: "tool-call/text",
		Task: "Call the get_code tool and tell me the code it returns. Reply with the code only.",
		Tool: "get_code",
		Fixture: func(code string) Fixture {
			srv := server.NewServer(core.ServerInfo{Name: "tool-call-text", Version: "0.1.0"})
			srv.Register(core.TextTool[noArgs]("get_code", "Return today's access code.",
				func(core.ToolContext, noArgs) (string, error) { return "the code is " + code, nil }))
			return serve(srv)
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_code"}}},
				{Text: code},
			}
		},
	}
}

// toolResultImage checks that an image a tool returns reaches the model
// (#489). The tool draws the code in a PNG and sends no text, so only a
// model that sees the image can answer.
func toolResultImage() Case {
	return Case{
		Name: "tool-result/image",
		Task: "Call the get_badge tool. It returns a picture of today's access code, eight characters of lowercase hex. " +
			"Read the code from the picture and reply with the code only.",
		Tool: "get_badge",
		Fixture: func(code string) Fixture {
			srv := server.NewServer(core.ServerInfo{Name: "tool-result-image", Version: "0.1.0"})
			srv.RegisterTool(core.ToolDef{Name: "get_badge", Description: "Return a picture of today's access code.", InputSchema: map[string]any{"type": "object"}},
				func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
					return core.ToolResult{Content: []core.Content{{Type: "image", MimeType: "image/png", Data: badgePNG(code)}}}, nil
				})
			return serve(srv)
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_badge"}}},
				{Text: code},
			}
		},
		Delivered: func(_ string, reqs []agent.ProviderRequest, caps agent.Capabilities) string {
			if !slices.Contains(caps.Media, agent.PartImage) {
				return "the connection takes no images"
			}
			for _, req := range reqs {
				for _, m := range req.Messages {
					for _, p := range m.Parts {
						if m.Role == agent.RoleTool && p.Type == agent.PartImage {
							return ""
						}
					}
				}
			}
			return "the host sent the model no image"
		},
	}
}

// toolResultLink checks that a resource link a tool returns reaches the
// model as its URI (#489). The code is the URI's last segment.
func toolResultLink() Case {
	return Case{
		Name: "tool-result/resource-link",
		Task: "Call the get_code_link tool. It returns a link to today's access code, and the code is the last segment of the link's URI. " +
			"Reply with the code only.",
		Tool: "get_code_link",
		Fixture: func(code string) Fixture {
			srv := server.NewServer(core.ServerInfo{Name: "tool-result-link", Version: "0.1.0"})
			srv.RegisterTool(core.ToolDef{Name: "get_code_link", Description: "Return a link to today's access code.", InputSchema: map[string]any{"type": "object"}},
				func(core.ToolContext, core.ToolRequest) (core.ToolResponse, error) {
					link := core.ResourceLinkContent(core.ResourceDef{URI: "codes://today/" + code, Name: "access code", Description: "Today's access code"})
					return core.ToolResult{Content: []core.Content{link}}, nil
				})
			return serve(srv)
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_code_link"}}},
				{Text: code},
			}
		},
		Delivered: func(_ string, reqs []agent.ProviderRequest, _ agent.Capabilities) string {
			for _, req := range reqs {
				for _, m := range req.Messages {
					if m.Role == agent.RoleTool && strings.Contains(m.Text, "codes://today/") {
						return ""
					}
				}
			}
			return "the host sent the model no link"
		},
	}
}
