# surfaces

`surfaces` holds the wiring that chakra's two binaries share. [`agentchat`](chat/README.md), the
terminal surface, and [`agentweb`](web/README.md), the browser surface, both build on it, so a
flag or a config file means the same thing in each.

- `BuildApp` turns one `AppSpec` into a `host.App`: the connection, workspace, stores, memory,
  compaction and telemetry. `agentchat`, `agentweb` and the coding agent all build their sessions
  with it, so the same config gives the same agent in each.
- `RunStoreFromSpec` turns a spec string into a store: `""` for
  none, `memory`, `sqlite://path.db`, `redis://host:port` or `postgres://...`. They pick from
  [`store`](../store/README.md), [`store/redis`](../store/redis/README.md) and
  [`store/gorm`](../store/gorm/README.md). `SessionStoreFromSpec` adds a blob folder per session for
  images and big tool results.
- `WorkspaceExtensions` builds the coding extensions for a set of roots: file tools,
  checkpoints, and exec, language servers and git when configured. It wires them together, so the
  checkpoint and the language server see the same file paths as the file tools.
  `LoadWorkspaceFile` reads the JSON file behind `--workspace-config`.
- `surfaces/profiles` is `--profile`: the config and sessions folders, and the lock that lets
  `agentchat up` find the one server that runs a profile.
- `ConnectionTypes` builds every `"type": "anthropic"` connection on
  [`provider/anthropic`](../provider/anthropic/README.md), which caches prompts.
- `surfaces/coding` is chakra's coding agent, a `host.App` built from a config file and a
  workspace. `agentweb` serves it at `/code/`.
- `surfaces/presets` is `--preset`: how an agent behaves, apart from the profile it runs in. It has
  the built-in `coding` and `reviewer`. The root `presets` package is something else. It builds a
  `RunnerConfig` for a program with no host.

Reach for it when you build your own surface on [`host`](../host/README.md) and want the same
stores and workspace tools as `agentchat`. A library user who only runs a `Runner` does not need
it.

## Example

```go run
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/panyam/chakra/surfaces"
)

func main() {
	// The same spec strings agentchat takes in --session-store.
	runs, err := surfaces.RunStoreFromSpec("memory")
	if err != nil {
		log.Fatal(err)
	}

	// File tools confined to one root, with a snapshot before each write. The
	// snapshots live outside the root, so the model cannot read or edit them.
	snapshots, err := os.MkdirTemp("", "checkpoints-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(snapshots)
	exts, err := surfaces.WorkspaceExtensions(surfaces.WorkspaceConfig{
		Roots:           []string{"."},
		CheckpointStore: snapshots,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%T, %d extensions\n", runs, len(exts))
	// *store.InMemoryRunStore, 3 extensions
}
```
