# store/redis

`store/redis` keeps runs, offloaded tool results and working memory in Redis, so they survive a
restart and several processes can share them. It implements the same seams as the in-process
stores in [`store`](../README.md).

| Type | Seam | Layout |
|---|---|---|
| `RunStore` (`New`) | `agent.RunStore` | `<prefix>:<runID>:meta`, `:messages` and `:events`, with JSON entries |
| `ToolResultStore` | `agent.ToolResultStore` | one key per result, with an optional TTL |
| `MemoryStore` | `agent.MemoryStore` | one hash per namespace. Recall matches by substring, like `store.InMemoryMemoryStore` |

`CreateRun` claims an ID with `SETNX`, so two processes that pick the same ID cannot overwrite
each other. `ForkRun` copies a run in one Lua script. On Redis Cluster, the source run's keys and the fork's keys
have to hash to one slot, so give the prefix a hash tag such as `{runs}`. The default prefixes start with
`mcpkit.agent.`, from when this code lived in mcpkit, and `WithKeyPrefix` changes them.

It is a separate module, so only code that imports it depends on go-redis. `agentchat
--session-store redis://host:port` uses it.

```bash
go get github.com/panyam/chakra/store/redis
```

## Example

```go run
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/alicebob/miniredis/v2"
	agent "github.com/panyam/chakra"
	redisstore "github.com/panyam/chakra/store/redis"
	"github.com/redis/go-redis/v9"
)

func main() {
	ctx := context.Background()

	// miniredis is an in-process Redis, so this runs anywhere. In production,
	// set Addr to a real server, such as "localhost:6379".
	srv, err := miniredis.Run()
	if err != nil {
		log.Fatal(err)
	}
	defer srv.Close()
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})

	runs := redisstore.New(client)
	if _, err := runs.CreateRun(ctx, agent.CreateRunRequest{RunID: "session-1"}); err != nil {
		log.Fatal(err)
	}
	_, err = runs.AppendMessages(ctx, agent.AppendMessagesRequest{
		RunID: "session-1",
		Messages: []agent.Message{
			{Role: agent.RoleUser, Text: "Hello."},
			{Role: agent.RoleAssistant, Text: "Hi! What's next?"},
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	// A second process with the same Redis loads the same run.
	again := redisstore.New(redis.NewClient(&redis.Options{Addr: srv.Addr()}))
	loaded, err := again.LoadRun(ctx, agent.LoadRunRequest{RunID: "session-1"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(loaded.Found, len(loaded.Run.Messages))
	fmt.Println(srv.Keys())
	// true 2
	// [mcpkit.agent.run:session-1:messages mcpkit.agent.run:session-1:meta]
}
```
