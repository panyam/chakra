# Quickstart

This page takes an empty directory to one agent turn. Step 1 runs a turn on a scripted model, with
no key and no server. Step 2 swaps in a real model and adds one MCP server's tools. You need Go
1.26 or later.

## Set up a module

```bash
mkdir hello-agent && cd hello-agent
go mod init hello-agent
go get github.com/panyam/chakra@v0.10.1
```

The root package is `github.com/panyam/chakra`, and its package name is `agent`. It holds the
Runner, which runs the loop. Each turn sends the conversation to a model, runs any tools the model
calls, and repeats until the model answers in plain text.

## Step 1: one turn on the stub provider

`chakratest.NewStubProvider` is a model that plays back scripted replies. It lets you see the loop
work before you pick a model. Save this as `main.go`:

```go run
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
)

func main() {
	// The stub plays scripted replies, so this runs with no key and no server.
	model := chakratest.NewStubProvider(chakratest.StubTurn{Text: "Hello! I'm a scripted reply."})

	runner, err := agent.NewRunner(agent.RunnerConfig{
		Provider:     model,
		Instructions: "You are a helpful assistant.",
	})
	if err != nil {
		log.Fatal(err)
	}

	history := []agent.Message{{Role: agent.RoleUser, Text: "Say hello."}}
	result, err := runner.Run(context.Background(), history, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
```

```bash
go run .
# Hello! I'm a scripted reply.
```

`Run` takes the history and returns what the turn added. `result.Text` is the model's last
message, and `result.Messages` holds every message the turn appended. To continue the
conversation, append those messages and the next user message to `history` and call `Run` again.
The third argument is an event callback. Pass a function there to stream text, tool calls and
usage as they happen.

## Step 2: a real model and one MCP server

Replace `main.go` with this. It talks to any OpenAI-compatible endpoint, such as OpenAI itself,
LM Studio, llama.cpp or vLLM. When `MCP_URL` is set, it connects to that MCP server and offers its
tools to the model.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/mcpkit/client"
	"github.com/panyam/mcpkit/core"
)

func main() {
	ctx := context.Background()

	model, err := provider.NewOpenAI(provider.OpenAIConfig{
		BaseURL: "https://api.openai.com/v1",
		APIKey:  os.Getenv("OPENAI_API_KEY"),
		Model:   "gpt-4.1-mini",
		// Without a cap, a long reply can stop early. See the note below.
		MaxTokens: 4096,
	})
	if err != nil {
		log.Fatal(err)
	}

	cfg := agent.RunnerConfig{
		Provider:     model,
		Instructions: "You are a helpful assistant. Use the tools when they help.",
	}

	// One MCP server's tools, over Streamable HTTP. The client must be
	// connected before the ClientSource wraps it.
	if url := os.Getenv("MCP_URL"); url != "" {
		mcp := client.NewClient(url, core.Implementation{Name: "hello-agent", Version: "0.1.0"})
		if err := mcp.Connect(ctx); err != nil {
			log.Fatal(err)
		}
		defer mcp.Close()
		cfg.Tools = agent.NewClientSource(mcp)
	}

	runner, err := agent.NewRunner(cfg)
	if err != nil {
		log.Fatal(err)
	}

	history := []agent.Message{{Role: agent.RoleUser, Text: "What tools do you have? Try one."}}
	result, err := runner.Run(ctx, history, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
```

```bash
OPENAI_API_KEY=... MCP_URL=http://localhost:8787/mcp go run .
```

For a local model, set `BaseURL` to the server's `/v1` root, such as `http://localhost:1234/v1`
for LM Studio, and leave `APIKey` empty. `provider.NewOllama` and `provider.NewLlamaCpp` are
presets for those two servers. For Claude, use `provider.NewAnthropic` with an
`AnthropicConfig`.

Always set `MaxTokens`. `provider.NewAnthropic` falls back to 4096 without one, and a local server
with none runs until its context is full. A reply cut off at the cap looks finished, so a long file
write or patch ends early and the turn carries on.

If you have no MCP server to hand, clone the repo and run `make pg`. It starts a demo server on
`:8787` before it opens the terminal chat.

## Where to go next

- [Design](DESIGN.md) covers the Runner, the provider and tool-source seams, and events.
- [Hook points](HOOKS.md) shows where a new behavior plugs in: turn start, each model call, each
  tool call, turn end, and events.
- [`provider`](../provider/README.md) lists the model providers, with retry and failover.
- [`store`](../store/README.md) keeps runs, large tool results and memories.
- [`memory`](../memory/README.md) gives an agent tools to remember and recall, and adds recall
  to each turn.
- [`think`](../think/README.md) spends several model calls on one answer: cascade, consensus and
  search.
- [`practice`](../practice/README.md) runs a check, such as the tests, before an answer counts.
- [`chakratest`](../chakratest/README.md) scripts a model for tests, as step 1 did.
- [`host`](../host/README.md) builds a whole application from a config file: servers, approvals,
  sessions and extensions. `agentchat` and `agentweb` are built on it.
