<p align="center">
  <img src="docs/assets/chakra-logo.svg" alt="chakra" width="128" height="128">
</p>

<h1 align="center">chakra</h1>

<p align="center">A Go agent SDK built on MCP.</p>

<p align="center">
  <a href="https://panyam.github.io/chakra/"><img src="https://img.shields.io/badge/docs-panyam.github.io%2Fchakra-blue" alt="Docs"></a>
  <a href="https://pkg.go.dev/github.com/panyam/chakra"><img src="https://pkg.go.dev/badge/github.com/panyam/chakra.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/panyam/chakra"><img src="https://goreportcard.com/badge/github.com/panyam/chakra" alt="Go Report Card"></a>
  <a href="https://github.com/panyam/chakra/actions/workflows/test.yml"><img src="https://github.com/panyam/chakra/actions/workflows/test.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/panyam/mcpkit"><img src="https://img.shields.io/badge/built%20on-mcpkit-4F7BFF" alt="Built on mcpkit"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/panyam/chakra" alt="License"></a>
  <a href="https://github.com/panyam/chakra/stargazers"><img src="https://img.shields.io/github/stars/panyam/chakra?style=social" alt="GitHub stars"></a>
</p>

<!-- Add once the first tag is pushed; until then it renders as "no releases":
  <a href="https://github.com/panyam/chakra/releases"><img src="https://img.shields.io/github/v/release/panyam/chakra?sort=semver" alt="Release"></a>
-->

It gives you a Provider seam over OpenAI-compatible and Anthropic
endpoints, a Runner loop with wire-serializable events, tool sources that federate any number of MCP
servers, tiered memory, durable run persistence with fork and rewind, approval gating, sub-agents,
and two ready-made surfaces (a terminal CLI and a web bridge).

It consumes [mcpkit](https://github.com/panyam/mcpkit) as an ordinary dependency. mcpkit is the
protocol layer; chakra is the agent layer above it.

## Status

Pre-1.0, and carrying no compatibility promise. Releases are tagged (`CHANGELOG.md` lists them), but
the surface still takes deliberate breaking reshapes between them.

The tree previously lived in `panyam/mcpkit`, first under `agent/` and then under
`experimental/agent/`. It moved here so the protocol surface could commit to API stability while the
agent surface kept breaking things. History came with it, so `git log` and `git blame` reach back
through both moves. When a commit message or doc predates the split, its issue numbers point at
`panyam/mcpkit`.

## Modules

Each of these is its own Go module, so only the modules that need a heavy dependency require it.
`make test` walks all of them.

| Module | What it is |
|---|---|
| `.` | The Runner and its seams, plus the packages below. Two direct requires, by constraint. |
| `host/` | Surface-agnostic host application core: config, connections, slash commands, approval. |
| `server/` | `HostService`: many clients on one live session, over Connect RPC. |
| `surfaces/chat/` | Terminal CLI (`agentchat`). Runs an agent, or attaches to a server with `--connect`. |
| `surfaces/web/` | The browser UI (`agentweb`), a DockView frontend over `server`. |
| `surfaces/` | Shared surface plumbing (run-store construction from a spec). |
| `store/redis/`, `store/gorm/` | RunStore and memory backends that need a driver. |
| `ext/files/` | Workspace file tools. Stale and ambiguous edits are refused. |
| `ext/exec/` | Allowlisted project commands, sandboxed on macOS and Linux. It refuses to start elsewhere, unless the config says `unconfined`. |
| `ext/checkpoint/` | Reversal seam (restore versus compensate) plus file checkpoints. |
| `ext/lsp/` | Language servers in the loop: diagnostics on two paths, symbol-addressed navigation. |
| `ext/agentsmd/` | Loads a repository's instruction files, such as `AGENTS.md`, into the agent's context. |
| `ext/git/` | Git tools for a coding agent: read-only by default, opt-in tools that change the repo. |
| `ext/policy/cedar/` | A `PolicyDecider` that checks each tool call against Cedar policies. |
| `ext/a2a/` | A2A agents: call a remote agent as a tool, and serve a Runner to A2A callers. |
| `provider/anthropic/` | A provider over Anthropic's official SDK, with prompt caching. |

The root module holds these packages. None of them adds a dependency.

| Package | What it holds |
|---|---|
| [`chakra`](https://pkg.go.dev/github.com/panyam/chakra) (package `agent`) | The Runner, the `Provider`, `ToolSource` and store seams, hooks, events, compaction and sub-agents. |
| [`provider`](provider/README.md) | Model providers: OpenAI-compatible, Ollama, llama.cpp, Responses, Anthropic, failover. |
| [`store`](store/README.md) | In-process run, tool-result and memory stores. |
| [`memory`](memory/README.md) | Remember, recall and forget tools, and context retrieval before each turn. |
| [`think`](think/README.md) | Consensus, cascade and search over several turns. |
| [`practice`](practice/README.md) | Checks that a turn has to pass before its answer counts, such as the tests. |
| [`procedure`](procedure/README.md) | Jobs whose steps are part code and part model, such as a refund check. |
| [`chakratest`](chakratest/README.md) | A scripted provider and embedder for tests and first runs. |

## Quick start

To use chakra as a library, start with [the quickstart](docs/QUICKSTART.md). It goes from an
empty module to one agent turn, first on a scripted model and then on a real one.

To try the terminal surface against a local OpenAI-compatible model and one MCP server:

```bash
cd surfaces/chat
go run . --model qwen2.5-7b-instruct \
  --base-url http://localhost:1234/v1 \
  --url http://localhost:8080/mcp
```

Or `make pg`, which boots a demo MCP server and drops you into the TUI wired to it.

`surfaces/chat/README.md` covers config files, auth modes, and per-server tool filtering. Runnable
examples live in `examples/`, and `examples/README.md` explains what each one demonstrates.

## Development

```bash
make test              # every module
make test-examples     # the SDK examples
make testall           # both, plus every gate below
make ci                # everything CI runs, group by group (scripts/ci.sh)
make tidy-all          # required after touching a shared import
make setup-hooks       # install local-ci's pre-commit and pre-push hooks
make pg                # playground: demo server + agentchat TUI
```

CI lives in `scripts/ci.sh`, on panyam/ci-actions' local-ci. Each job in
`.github/workflows/test.yml` sets up tools and runs one `make ci-<group>`: `ci-gates`, `ci-static`, `ci-test`,
`ci-test-web`, `ci-test-web-e2e` and `ci-test-examples`. `make ci` runs every group, and
`scripts/local-ci check-workflows` fails if a workflow step runs anything else. devci runs
`make ci-slots` once it has slots (`devci install -slots 4`). It's the same groups, with the shards
side by side. `make hooks` installs
local-ci's pre-push hook, which runs `make prepush` while CI runs on GitHub.

Three gates run in CI and in the pre-push hook:

| Gate | Catches |
|---|---|
| `make check-no-binaries` | an executable, an archive, or a binary file over 1 MB tracked in the repo, detected by content rather than filename |
| `make check-ext-isolation` | one `ext/` module directly requiring another |
| `make check-dep-consistency` | a third-party dependency pinned at two versions across modules |

The last one is not bookkeeping. Every module replaces its siblings by relative path, so third-party
deps resolve through MVS, which takes the maximum required version across the graph. Suppose one
module bumps a dependency. Its siblings now build against the bumped version too, silently. If the
bump is API-breaking, a sibling fails without its `go.mod` ever changing. The gate found a real
split (`golang.org/x/sys`) on its first run.

`make tidy-all` matters for the same reason. Changing a shared import can drift the `go.sum` of a
module you never opened, and CI then fails somewhere unrelated.

## Releasing

Every module is tagged at one version, so `go get github.com/panyam/chakra/<module>@vX.Y.Z` resolves
consistently:

```bash
make bump-siblings V=v0.1.0   # repoint intra-repo requires, then tidy
git commit -am "release: v0.1.0"
make tag-push V=v0.1.0        # tag root + every module, push
```

With the repo's CI on this machine (local-ci's local mode), devci runs `make tag-next` after each
green run on main. It tags the next patch version with dagbump, and `dagbump publish` makes the
GitHub release later.

`bump-siblings` is easy to skip, and skipping it is expensive. Go ignores `replace` outside the main
module. So if a sibling requirement names a version that was never tagged, the tree still builds
here, but nobody outside this repo can resolve it. Under mcpkit the tree sat in that state on
purpose. Here it should never be in that state.

## Where knowledge lives

- `AGENTS.md` — the traps that cause wrong edits. Read before editing.
- `CONSTRAINTS.md` — enforceable invariants (A1 through A10), each with a verify recipe.
- `NOTES.md` — why the code is shaped this way and what bit us.
- `docs/` — design frames (`DESIGN.md`, `COMPOSITION.md`, `MEMORY_FLOW.md`),
  the roadmap and phase status (`SDK_ROADMAP.md`), and the web UI epic.

## License

See `LICENSE`.
