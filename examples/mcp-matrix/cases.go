package matrix

import (
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
	"github.com/panyam/mcpkit/server"
)

// Cases is every case the matrix runs, in table order.
func Cases() []Case {
	return []Case{toolCallText()}
}

type noArgs struct{}

// toolCallText is the baseline. A tool returns text, and the model reads it
// back. If this row fails for a model, every other row is moot for it.
func toolCallText() Case {
	return Case{
		Name: "tool-call/text",
		Task: "Call the get_code tool and tell me the code it returns. Reply with the code only.",
		Tool: "get_code",
		Server: func(code string) *server.Server {
			srv := server.NewServer(core.ServerInfo{Name: "tool-call-text", Version: "0.1.0"})
			srv.Register(core.TextTool[noArgs]("get_code", "Return today's access code.",
				func(core.ToolContext, noArgs) (string, error) { return "the code is " + code, nil }))
			return srv
		},
		Script: func(code string) []chakratest.StubTurn {
			return []chakratest.StubTurn{
				{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "get_code"}}},
				{Text: code},
			}
		},
	}
}
