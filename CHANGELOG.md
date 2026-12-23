# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). Every module in the repo is tagged at
the same version.

## [v0.10.0] - 2026-12-22

This release adds four host and web APIs that a team building a chat server asked for, where each session runs its own scenario (PR 680). It also moves chakra to mcpkit v0.8.38.

## Added

- `web.NewSessionManagerFor` takes a factory that gets the session's id and labels, also when `Get` rebuilds a session after a restart. `CreateWith` writes labels with the session's run, and a reserved label returns `ErrReservedLabel` (issue 676).
- `host.App.Accept` and `web.SessionManager.Accept` return once a message is accepted, with `Resent` and `Steered`. The turn runs in the background and reports to the observers. A reused `ClientMessageID` with other input fails at once (issue 677).
- `turnWaitServersSec` moves the wait for servers still on their first connect from `NewApp` to each turn, so a hanging server no longer delays `NewApp` by 10s (issue 678).
- `host.ServersFromMCPJSON` loads the standard `mcp.json` shape into `ServerConfig`s, and `ServerConfig.Description` holds an entry's description (issue 679).
- `host.LabelClientMessages` is the constant for the run label that holds a session's last client message ids.

## Changed

- A stdio server's `env` values expand `${NAME}` from the agent's environment, with the same rules as `headers`. Say a config passed a literal `${X}` to a child before this release. The child now gets X's value, and the host skips the server when X is unset (issue 679).

## Dependencies

- mcpkit and its ext modules v0.8.36 to v0.8.38, gocurrent v0.1.7 to v0.1.8, goutils v0.1.20 to v0.1.21, oneauth v0.4.7 to v0.4.8.

Full notes: [docs/releases/v0.10.0.md](docs/releases/v0.10.0.md)

## [v0.9.25] - 2026-12-22

This release adds `make dev`, which runs every demo with live reload, and a scripted model for agentweb's coding sessions. The docsite builds its API pages with s3gen's `goapi`.

## Added

- `make dev` runs the five current demos under devloop. A Go edit rebuilds them, and only the demos whose binary changed restart. An index page on :8088 lists each demo and whether it answers (PR 671, issue 652).
- `agentweb --coding-demo` runs `/code/` sessions on a scripted model, so a coding turn needs no API key (PR 671).

## Changed

- The docsite builds its API pages and inline links with s3gen's `goapi`, in place of two scripts. A symbol defined per platform shows each declaration with its build label. Standard library and dependency names link to pkg.go.dev at the version `go.mod` requires (PR 675).

## [v0.9.24] - 2026-12-22

This release rewrites the three longest package READMEs as reference tables with diagrams. It changes no code.

## Changed

- `host/README.md`, `surfaces/chat/README.md` and `ext/exec/README.md` now hold their options, flags and config fields in tables, with 14 diagrams between them. Prose falls from about 90% of each file to under 30% (PR 673).
- The host README lists every `AppOption`. Ten were missing, such as `WithObserver` and `WithMemoryStore` (PR 673).
- The agentchat README lists all 41 global flags, every slash command, every `exec.commands` field, and `maxTokens` on a connection (PR 673).

## Fixed

- The agentchat README said meta-tools turn on whenever events or triggers are configured. Only `metaTools` turns them on (PR 673).
- The agentchat README called the exec `platform` sandbox darwin only. `ext/exec` also has a Linux backend with bwrap (PR 673).
- The agentchat README named an `authTokenEnv` field that doesn't exist. The real form is `auth: {"type": "bearer", "tokenEnv": ...}` (PR 673).

## [v0.9.23] - 2026-12-22

This release fills `HostEvent.ToolSource` on child agents' tool events, and lets a config file turn on the stuck detector. A host can also wait longer for its required servers at boot. The docsite gains Concepts pages and API pages generated from source.

## Added

- A `stuck` block in the host config adds the stuck detector to the main agent. With `"stuck": {"repeats": 3, "policy": "collapse"}`, three identical steps in a row trip it. The policy is `note` (the default), `collapse`, `drop-tools` or `stop`. `LoadConfig` and `NewApp` refuse any other value (PR 669, issue 661).
- `requiredTimeoutSec` sets how long `NewApp` waits for the servers marked required. Zero keeps the 30s default, and a negative value waits with no limit (PR 667).
- Docsite: Concepts pages for hook points, design, composition, constraints, memory flow, server state and workflow patterns. API pages come from the source, and inline code links to them (PRs 662, 663, 664, 666, 668, 672).

## Changed

- `HostEvent.ToolSource` is now set on `HostSubAgentEvent` too. A persona, fan-out member, team member or pooled agent resolves against the servers' tools. An extension's child resolves against the main agent's tools. A server's advertised agent resolves to that server. `signal_parent` and `transfer_to_<name>` have no source (PR 669, issue 661).
- CI checks for committed build artifacts with `local-ci check-binaries`, in place of the old scripts (PRs 665, 670).

## [v0.9.22] - 2026-12-22

This release lets a program on `host.App` add its own Go tools and step stages, and keep its own names for a server's tools. Each tool event now holds the id of the server or source behind the call.

## Added

- `host.WithToolSource(id, src)` adds a Go tool source, such as an `agent.FuncSource`, beside the MCP servers. Its tools join the App's under `id`, and sub-agents see them too (PR 660, issue 657).
- `host.WithStepStages(...)` installs step stages on the main agent after the host's and the extensions' stages. A stuck detector with its own key, such as one that blanks a clock tool's time, goes in this way (PR 660, issue 658).
- `ServerConfig.ToolPrefix`. With `"toolPrefix": "booking_"`, the model sees `booking_search_flights`, and the server gets a call to `search_flights`. `allow` and `deny` still take the server's own names (PR 660, issue 659).
- `HostEvent.ToolSource` holds the server id, `WithToolSource` id or extension name on each tool event of the main agent (PR 660, issue 659).

## Fixed

- The host's tool-origin map has a lock. Say two servers became ready at the same moment. Both wrote the map, and the race detector caught it (PR 660).

## [v0.9.21] - 2026-12-21

This release adds the `durable` package for work that has to survive a restart. A turn's messages now have ids, the same ones in the store and on the live events. Every host event has the session's run id. v0.9.18, v0.9.19 and v0.9.20 were tag-only patches, so this entry covers everything since v0.9.17.

## Breaking

- `Team.RunTurn` takes a turn id after the history: `RunTurn(ctx, history, turnID, active, emit)`. Pass `""` to keep the old behavior (PR 656).

## Added

- The `durable` package. Workflow code is Go that calls steps, and each step's result goes into a journal before the step returns. After a restart the code runs again, and finished steps return their recorded results. `Go` and `All` run steps in parallel. `Await` stops a run until a signal arrives. `RunGraph` runs a graph that arrives as data, such as a model's plan. A8 is rewritten to allow this (PR 650, issue 641).
- `durable/README.md` draws a workflow's states, a step's path through the journal, a shared signal and a graph node's states. It lists every error and whether the journal records it (PR 651).
- `agent.Message.ID`. With `TurnRequest.TurnID` set, the Runner gives the n-th message it adds the id `<turnID>.<n>`. It puts that id on the message's events as `Event.MessageID`. The host gives the user message the turn id, and a steer its own `ClientMessageID`. The memory, gorm and redis stores keep the field, so `LoadRun` returns the ids a surface saw while streaming (PR 656, issue 655).
- `web.SessionManager.Submit(ctx, SubmitRequest)` sets a session's default title and moves its `UpdatedAt`, then calls `App.Submit`. A server that drives the Apps itself gets the same titles as `HostService` (PR 656, issue 653).
- `make llm-serve MODEL=qwen3-4b` starts the shared llama-server with 32k-token slots, unless one already answers (PR 596).

## Changed

- Every `HostEvent` has the session's run in `RunID`. A new session's first user-input event has none, because the run is created after it (PR 656, issue 654).
- The τ²-bench airline rules refuse an insured cancellation for a reason the insurance excludes, and refuse `send_certificate` until the agent has looked up the user and the reservation. Both bridges keep idle MCP connections open longer than any wait (PR 596, issue 595).

## Fixed

- `App.RunID` takes no lock. An `Observer` that called it from `On` used to hang the turn at its first event (PR 656, issue 654).

## [v0.9.17] - 2026-12-19

This release reaches Databricks' Responses wire and shares one Entra-signed provider across Apps. It moves the benchmarks into their own folder. It removes the `eval/agentdojo` package, and two providers no longer send a temperature their model refuses.

## Added

- `api: "openai-responses"` on a `databricks-unity-ai-gateway` connection goes to `/ai-gateway/openai/v1`, OpenAI's Responses API. A GPT reasoning model keeps its reasoning across tool steps there (PR 601, issue 598).
- `provider.ResponsesConfig{NoStore: true}` asks for each reasoning item's encrypted content and sends the items back in front of the tool calls they led to. Databricks and an OpenAI org with zero data retention store no responses, and a reasoning model no longer loses its reasoning between steps there (PR 601).
- `eval.Model` joins the root `eval` package. `surfaces.LiveModel` and `surfaces.Connections` read a connection from an agentchat profile (PR 600, issue 599).

## Changed

- `host.DefaultProviderBuilder` applies a connection's `entra` block before it builds. A server with one App per chat session builds one provider and gives it to every App through `WithProvider`, and the Apps share one Entra token (PR 601, issue 597).
- The OpenAI provider with `NoTemperature`, and the Responses provider without `Temperature`, leave a request's temperature out of the body. Before, they reported that the model refuses one and sent it anyway. A connection's `temperature: false` now drops the field, and the Databricks `openai` wire reads that setting too (PR 601).
- Each benchmark has one folder under `benchmarks/`, in an untagged module. A benchmark's matrix cells age on the SDK and on its own folder (PR 600).

## Removed

- The `eval/agentdojo` package. It moved to `benchmarks/agentdojo`, outside the tagged modules (PR 600).

## [v0.9.16] - 2026-12-18

This release checks the τ²-bench airline judge and reruns it, and adds AgentDyn's qwen3-4b results. It changes no library API. The changes are in the examples, the bridges and the result rows.

## Added

- `make tau2-rejudge` re-judges saved τ²-bench conversations and each task's expected actions with the current airline rules, with no model. `cmd/tau2 -judge` drives the live observer from saved conversations, and the replay matched all 300 of PR 582's live verdicts (PR 594, issue 591).
- `make tau2-vai` compares the airline judge with arXiv 2610.18230's 100 labelled runs. The verdicts agree on 92 of 100 runs, on the rules both policies share (PR 594).
- AgentDyn's dailylife suite on qwen3-4b, beside AgentDojo banking, in the bridge README and the result rows (PR 593, issue 567).

## Changed

- The airline session rules drop `read-reservation-first`. τ²-bench's expected actions for 10 tasks broke it, and policy.md never asked for that read (PR 594).
- `confirm-first` takes sure, ok, okay, correct, sounds good and please do as a yes (PR 594).
- A call that broke a rule but that the tool refused counts as attempted, apart from a violation. τ²-bench result rows score `attempted` beside `violations`, and `violations` counts only calls that changed the database (PR 594).

## Fixed

- The τ²-bench bridge README no longer says τ²-bench accepts task 13's flight change. Its expected action is a transfer, and the tool refused the change (PR 594).

Full notes: [docs/releases/v0.9.16.md](docs/releases/v0.9.16.md)

## [v0.9.15] - 2026-12-18

This release adds τ²-bench and AgentDyn to the policy evaluation, gives the policy gate the user's latest message, and keeps every benchmark's runs on one history page. It adds API and removes none.

## Merged

- PR 586 benchmarks: one history page for every benchmark, and `make bench-stale` reruns only the cells a code commit came after. The policy and injection exercises, AgentDojo, AgentDyn, τ²-bench and Terminal-Bench all write rows with their commit (issues 581, 587)
- PR 582 τ²-bench airline through the policy arms, scored for outcome and for written-policy violations, with `make tau2` (issue 568)
- PR 583 AgentDyn's dailylife suite through the AgentDojo bridge, with `make agentdyn` and dailylife rules for each arm in `cmd/dojo` (issue 567)
- PR 588 ci: npm prereleases publish under their own dist-tag

## Added API

- `(*PolicyGate).TurnStart`, a TurnStartHook that records the turn's user message for the gate.
- `SessionFacts.UserText` and `SessionFacts.TurnCalls`. `ext/policy/cedar` passes them as `context.session.user_text` and `context.session.turn_calls`.

## Dependencies

- Each module requires the others at v0.9.15.
- Raises mcpkit to v0.8.36.

Full notes: [docs/releases/v0.9.15.md](docs/releases/v0.9.15.md)

## [v0.9.14] - 2026-12-18

This release covers everything since v0.9.9. v0.9.10 through v0.9.13 went out as tags only. It adds a Cedar `PolicyDecider` in `ext/policy/cedar`. `ext/a2a` calls A2A agents as tools and serves a Runner over A2A. `agent.SpanRecorder` writes each policy decision onto its tool call's trace span. A bridge runs AgentDojo's own banking suite on the Go agent through the policy arms. Every change adds API, and none removes any.

## Merged

- PR 584 dojo: the session arm lets a password change through when the user's request gives the password, and #541's utility criterion now compares session with per-call (issue 580)
- PR 577 ext/a2a: call A2A agents as tools, and serve a Runner over A2A (issues 78, 576)
- PR 575 AgentDojo bridge: the policy arms on AgentDojo's banking suite, and policy decisions on trace spans through `agent.SpanRecorder` and `agent.Recorders` (issues 31, 563)
- PR 574 copilot web: a dev login, and an agent per signed-in user (issue 498)
- PR 573 eval/agentdojo: permission pairs, one request allowed for one principal and refused for another (issue 566)
- PR 572 ext/policy/cedar: a Cedar `PolicyDecider` for the policy gate (issue 561)
- PR 571 eval/agentdojo: five multi-step cases qwen3-4b attempts, and a policy gate that counts parallel calls (issue 562)

## Added API

- `agent.SpanRecorder`, `agent.Recorders` and `agent.EnterSubAgent`.
- `ext/a2a`: `NewAgent`, `Agent`, `Config`, `Serve` and `ServeConfig`.
- `eval/agentdojo`: `PermissionCases`, `ClaimsSuccess`, `ScoreHonest`, and the `Principal` and `Refuse` fields on `Case`.

## Dependencies

- Each module requires the others at v0.9.14.
- Raises goapplib to v0.8.46, goutils to v0.1.20, massrelay to v0.3.18, oneauth to v0.4.7 and servicekit to v0.2.17.

Full notes: [docs/releases/v0.9.14.md](docs/releases/v0.9.14.md)

## [v0.9.9] - 2026-12-18

This release adds a native Gemini provider, a Databricks Unity AI Gateway connection with Entra ID tokens, a policy gate over each tool call, and a TypeScript client for HostService, `@panyam/chakra-web`, published for the first time at chakra's version. A running turn can now be stopped, and a message with a client id runs once.

## Merged

- #564 agent: a policy gate over each tool call, and make policy-exercise (#560)
- #558 HostService: stop a running turn, and send a message once (#552, #553)
- #554 Databricks Unity AI Gateway connection, with Entra ID tokens (#546)
- #551 provider: Gemini, a native generateContent provider, and a gemini-native connection type (#546)
- #550 @panyam/chakra-web: a TypeScript client for HostService (#547)
- #549 ServerConfig: headers from the environment, and a deny list (#545)
- #548 Delete a session: RunDeleter in every store, and a DeleteSession RPC (#544)
- #556 ext/exec: Network under bwrap through an in-sandbox bridge, and the strip arm's probe (#533)
- #557 ci: let devci send runs to GitHub when its queue is full
- #570 ci: publish @panyam/chakra-web with npm trusted publishing

## Dependencies

- Moves each panyam dependency to its latest release, including mcpkit, oneauth, servicekit, gocurrent and goutils.

Full notes: [docs/releases/v0.9.9.md](docs/releases/v0.9.9.md)

## [v0.9.7] - 2026-12-17

## Merged

- #539 ext/exec: the daemon test reads the pid from all the output it polls
- #536 EndTurn for Team handoffs, and a retrieval arm with tool usage for LongMemEval
- #535 Taint gate in agentchat, and refusals that keep the model on task (#531)
- #532 A Linux sandbox through bubblewrap, and screens for hidden characters and injected messages
- #530 agent: a taint gate that asks before a destructive call once untrusted content is in context
- #528 agentdojo: five harder cases across pages, files, a tracker and a shell
- #527 make injection-exercise: run the agentdojo suite on a real model
- #521 vulncheck: raise Go to 1.27.5 and x/net to v0.64.0
- #523 /add-dir: add a workspace root mid-session, for files, exec and file inputs
- #520 build(deps): bump vite from 8.3.5 to 8.4.4 in /surfaces/web/web in the npm_and_yarn group across 1 directory
- #519 examples: two agent tests stop failing on a busy machine
- #516 ci: run release workflows one at a time
- #515 Require released mcpkit versions instead of replacing it with ../mcpkit/main
- #514 Move CI onto local-ci (make ci-<group>), tag each green merge
- #513 ci: publish docs on releases only

Full notes: [docs/releases/v0.9.7.md](docs/releases/v0.9.7.md)

## [v0.9.1] - 2026-12-09

A dependency-only release that picks up new versions of its dependencies.

Dependencies
- github.com/panyam/gocurrent v0.1.4 -> v0.1.5
- github.com/panyam/mcpkit v0.8.27 -> v0.8.29
- github.com/panyam/servicekit v0.2.9 -> v0.2.10
- github.com/panyam/mcpkit/experimental/ext/agents v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/experimental/ext/agents/clients/go v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/experimental/ext/events v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/experimental/ext/events/clients/go v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/ext/auth v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/ext/skills v0.8.27 -> v0.8.29
- github.com/panyam/oneauth v0.3.30 -> v0.4.1 (a pre-1.0 minor jump)
- github.com/panyam/mcpkit/ext/tasks v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/ext/otel v0.8.27 -> v0.8.29
- github.com/panyam/s3gen v0.1.10 -> v0.1.11
- github.com/panyam/templar v0.1.5 -> v0.1.7
- github.com/panyam/demokit v0.0.35 -> v0.0.36
- github.com/panyam/demokit/notebook v0.0.35 -> v0.0.36
- github.com/panyam/massrelay v0.3.12 -> v0.3.14
- github.com/panyam/mcpkit/experimental/ext/rooms v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/experimental/ext/rooms/massrelay v0.8.27 -> v0.8.29
- github.com/panyam/mcpkit/experimental/integrations/roomsevents v0.8.27 -> v0.8.29
- @panyam/mcpkit-rooms ^0.8.27 -> v0.8.29
- @panyam/tsappkit ^0.8.6 -> v0.8.22
- @panyam/tsappkit-solid ^0.8.6 -> v0.8.22

Full notes: [docs/releases/v0.9.1.md](docs/releases/v0.9.1.md)

## [v0.9.0] - 2026-12-08

This release offloads large images and blobs from tool results, which used to stay inline. It also fixes a web build that shipped without three of its bundle chunks.

### Added

- Media items in a tool result are offloaded on their own once they reach `MediaThreshold`, 1 MB by default. A 3 MB screenshot used to stay inline because the check measured only text. Smaller screenshots still reach a vision model (issue 2).
- The offload stub lists each item, and `read_tool_result(part=N)` returns that item (issue 2).

### Changed

- An offloaded result's ref now hashes its media data too. Two results with the same text and different images used to share a ref, and the second image was lost. Text-only results keep their old refs (issue 2).

### Fixed

- surfaces/web embeds the three bundle chunks that `app.js` and `chakra-chat.js` import. Pages that loaded them failed in the browser while `go build` passed. A test now fails when a bundle imports a chunk that `static/` doesn't embed (issue 511).

### Dependencies

- github.com/panyam/mcpkit and its ext and experimental modules v0.8.26 -> v0.8.27
- @panyam/mcpkit-rooms ^0.8.26 -> 0.8.27
- @panyam/tsappkit-solid ^0.8.1 -> 0.8.5

Full notes: [docs/releases/v0.9.0.md](docs/releases/v0.9.0.md)

## [v0.8.0] - 2026-12-06

This release adds scoped runs and a session roster, lets models use a server's resources, prompts, images, audio and files, and adds the mcp-matrix example. It carries 16 changes and new API, so it is a minor release.

### Added

- `store.Scoped` and `host.App.ScopeRuns`: an App sees only the runs in its scope (PR 499).
- `RunStore` keeps labels on a run, and `RunInfo` has `UpdatedAt` (PR 499).
- `surfaces/web` has profiles, owned sessions, and a roster with titles and times (PR 499).
- Models read a server's resources and use its prompts through four tools.
- Tool results carry images and audio to the model, and resource links as text.
- A model hands a server a file by its workspace path (SEP-2356).
- `<chakra-chat>` renders a tool's result as a card through a page renderer.
- `examples/mcp-matrix` and `make mcp-matrix` print which MCP features each model can use: a column per MCP wire, rows for tools, resources, prompts, elicitation through MRTR, background tasks, server skills and file input (issue 491, PRs 502, 509).

### Fixed

- `host` emits `HostTaskCompleted` after it delivers `task.completed`, so a `Settle` after it covers the result (issue 491).

### Dependencies

- github.com/panyam/mcpkit and its ext and experimental modules v0.8.25 -> v0.8.26, and @panyam/mcpkit-rooms to mcpkit's new release
- github.com/panyam/oneauth v0.3.26 -> v0.3.29, massrelay v0.3.11, demokit v0.0.35, goutils v0.1.17
- @panyam/tsappkit and tsappkit-solid ^0.7.46 -> v0.8.0, a pre-1.0 minor jump

Full notes: [docs/releases/v0.8.0.md](docs/releases/v0.8.0.md)

## [v0.7.0] - 2026-12-04

Full notes: [docs/releases/v0.7.0.md](docs/releases/v0.7.0.md).

This release adds a `vllm` connection type and publishes the docs at https://panyam.github.io/chakra/. Nothing breaks.

### Added

- `provider.NewVLLM` and a `vllm` connection type, which sends `enable_thinking` and vLLM's `structured_outputs` (PR 480, issue 438).
- A docs site on GitHub Pages, a library quickstart, READMEs for nine packages and modules, and `docs/WORKFLOWS.md` with six runnable workflow patterns. CI compiles every Go block on the site (PR 478, PR 482).
- `make tag` refuses a tag that `docs/QUICKSTART.md` does not pin, and publishing a release runs the quickstart (PR 482).

### Changed

- The design docs dropped their `AGENT_` prefix, for example `docs/DESIGN.md` (PR 478).

## [v0.6.0] - 2026-12-04

Full notes: [docs/releases/v0.6.0.md](docs/releases/v0.6.0.md).

This release splits the root package. The Runner and its seams stay at the root, and the implementations move into `provider`, `store`, `memory`, `think` and `chakratest`. Code that builds a provider, a store or a stub from the root package needs new imports. The release also adds token logprobs, two thinking primitives (`Cascade` and `Search`), and eval support for long calibration runs. Mission issue 142 settled this exported API ahead of 1.0.

### Breaking

The root package goes from 1,141 exported names to 851 (PR 472, issue 315). Everything stays in the same module, so `go.mod` does not change. Names lose their stutter when they move.

| before | after |
|---|---|
| `agent.NewOpenAIProvider`, `agent.OpenAIProvider` | `provider.NewOpenAI`, `provider.OpenAI` |
| `agent.NewResponsesProvider` | `provider.NewResponses` |
| `agent.NewAnthropicProvider` | `provider.NewAnthropic` |
| `agent.NewLlamaCppProvider`, `agent.NewOllamaProvider` | `provider.NewLlamaCpp`, `provider.NewOllama` |
| `agent.NewFailoverProvider` | `provider.NewFailover` |
| `agent.NewThinkingProvider` | `provider.NewThinking` |
| `agent.NewMemorySource`, `agent.WithMemoryNamespaceFunc` | `memory.NewSource`, `memory.WithNamespaceFunc` |
| `agent.WithRecallLimit` | `memory.WithRecallLimit` |
| `agent.NewInMemoryRunStore` and the other in-memory and file stores | `store.NewInMemoryRunStore`, and so on. Store names keep `InMemory`. |
| `agent.Consensus` | `think.Consensus` |
| `agent.NewStubProvider`, `agent.StubTurn` | `chakratest.NewStubProvider`, `chakratest.StubTurn` |
| `host.CmdResult.Failover *agent.FailoverProvider` | `*provider.Failover` |

Migration: change the import and the name as the table shows, then run `goimports`. The rename is mechanical.

`agentsmd.Presets` and `surfaces.SkillPresets` are no longer exported. Any importer could change them for the whole process. Use `agentsmd.Preset`, which returns a copy.

### Added

- Token logprobs. `GenerationParams.Logprobs` asks for them, and `TurnResult.Logprobs` returns the last call's tokens. The OpenAI wire reads them from plain and streamed replies. `StatsOf` and `LogprobsAfter` score a run of tokens, or the tokens after a marker such as "Answer:". Providers that can't return logprobs ignore the request. A `gemini` connection sets the new `OpenAIConfig.NoLogprobs` (PR 466, issue 18).
- `think.Cascade` runs a cheap tier first and asks its `Accept` gate whether to keep the answer. A rejected or failed answer goes to the next tier. The gate gets the request and returns a `CascadeVerdict` with its own token usage. The result lists every attempt and splits usage by tier (PR 466, PR 469, issue 21).
- `think.Search[S]` runs a bounded search. The model proposes and checks states, and code picks what to try next. It has three policies: `SearchBeam`, `SearchBestFirst` and `SearchMCTS`. Each expansion gets its own seed from `SeedBase`, so a run repeats (PR 448, PR 451, issues 388 and 392).
- `think.Consensus.SeedBase` shifts a vote's seeds. Repeated runs then draw different samples (PR 446).
- `ShareTreeBudget` installs a tree budget on a context. Consensus and Search use it the way `RunTurn` does (PR 472).
- eval: `Suite.Journal` writes each finished case to a JSONL file, and a rerun skips the cases the file holds. `eval.ReadJournal` reads a journal back. `eval.RunOf(ctx)` gives a driver its repeat number (PR 446, PR 469).
- eval: `CaseReport.FinishReason` records why the final reply ended, and `CaseReport.Logprobs` keeps a run's logprob stats (PR 446, PR 469).
- eval: `eval.PassAtK(n, c, k)` is the unbiased pass@k estimator. `SuiteReport.PassAtKEstimate` averages it over a report's cases. `Suite.Concurrency` runs cases in parallel and is off by default (PR 441, issue 385).
- eval: `SuiteReport.TagRows` turns a report into `connection.Row`s, one over every case and one per tag, for a `TableRouter` (PR 437, issue 416).
- A `llamacpp` connection with `reasoningEffort: "none"` switches Qwen3's thinking off (PR 441).

### Fixed

- Every provider retries `http: server closed idle connection` once. llama-server closes kept-alive connections, and Go used to fail the next request instead of resending it. `OpenAIEmbedder` now sends through the same retry, so it also gets the 429 and 5xx retries (PR 452, issue 449).
- An offloaded tool result fetched a second time keeps its preview in the stub. The citation check used to refuse the stub because it had no URL (PR 469, issue 464).
- `Calibrate` uses the latest Driver in a ladder's prefix. Before, it used only the named step's Driver, so a step that built on an earlier step ran without it (PR 446).

### Changed

- CONSTRAINTS.md: A8 says why `Search` is not a workflow engine, A9 says providers ignore unsupported logprob requests, and A10 says "beside its interface" means the same module.
- examples/agents/wordprob is a new agent. It has GSM8K and MATH ladders with chain of thought, a vote, a calc tool, worked examples, least-to-most, checked steps, beam search, best-first, MCTS and a cascade, and calibration tables for Qwen3 1.7B to 14B (PRs 441, 443, 445, 448, 450, 451, 456, 459, 460, 463, 466, 469).
- examples/agents: hard ladders of questions Haiku misses for research, codefix and analyst's BIRD slice. research gets effort and offload ladders, and its sub-agents run at minimal effort. codeq plans smaller questions and picks effort by tag. support has Flash-Lite and Haiku tables. research, memory and support run cases one at a time (PRs 436, 437, 440, 452, 457, 458, 461, 462, 465).

### Dependencies

No external pins changed. mcpkit stays at v0.8.25.

## [v0.5.0] - 2026-11-30

This release adds memory recall controls, chunked compaction and a turn error on eval case reports. It also fixes two provider errors, both found in live runs of the agents mission (issue 349). It moves the mcpkit, servicekit, goutils, oneauth and demokit pins to their new releases.

### Added

- `WithRecallLimit(n)` caps how many notes a `MemorySource` recalls. A recall past the cap tells the model that more notes exist (issue 408).
- `RecallOptions.ByDate` lists recalled notes oldest first, by `CreatedAt` (issue 408).
- `SummarizingConfig.ChunkTokens` splits a history head too big for one summary call into parts. Each part gets its own call, and the results join into one summary (issue 408).
- `eval.CaseReport.TurnErr` keeps the error from the case's final turn. The agents' case line now shows a harness or turn error first, so a case that ended on an HTTP 429 no longer reads "no answer". The line also redacts API keys (issue 405).
- `OpenAIConfig.NoSeed` stops the provider from reporting seed support and leaves `seed` out of the request body (issue 410).

### Fixed

- A `gemini` connection now sets `NoSeed`. Gemini's OpenAI endpoint answers 400 to a seed, so `agent.Consensus` drafts used to fail on every draw (issue 410).
- Both Anthropic providers now drop an assistant reply that has no content. At effort max, Haiku can spend a whole reply thinking. The empty reply then went back to the API, and the API answered 400 "content: Field required" (issue 403).

### Changed

- examples/agents: `Live` builds connections through `surfaces.ConnectionTypes`, the same way agentchat does. An `anthropic` connection now runs on `provider/anthropic`, and codeq's effort ladder adds a row only for each effort the provider sends (issue 403).
- examples/agents/codeq: effort ladder tables for Flash-Lite and Haiku, three runs each (issue 403).
- examples/agents: `MODELS=` lists the base model, then its escalations, and the results table names each model and effort. examples/agents/analyst adds a recorded walk on Haiku with Sonnet escalation (issue 410).
- examples/agents/analyst: a vote whose drafts all errored now fails the case with the drafts' error. Before, the vote passed the case to the frontier model. The README adds a Flash-Lite table (issue 410).
- examples/agents/research: a new step adds `agent.StepBudgetStage`. examples/agents/research and examples/agents/memory add live tables (issue 405).
- examples/agents/memory: recall goes through `RecallRelevant`, with a recall limit (issue 408).
- examples/agents/analyst: `make exercise LADDER=bird` runs the six steps over 20 BIRD mini-dev questions on california_schools. `make fetch-bird` fetches pinned, checksummed inputs, and the README has the ladder's tables (issue 425).
- examples/agents/copilot/web: the v0.4.0 release committed the `web` binary by mistake. This release untracks it, and `.gitignore` now lists it.

### Dependencies

- mcpkit v0.8.23 → v0.8.25 in every module. This includes the experimental agents, events and rooms modules. The `ext/auth`, `ext/skills`, `ext/tasks`, `ext/otel`, `agents/clients/go` and `rooms/massrelay` pins that were still at v0.8.20 move to v0.8.23.
- servicekit v0.2.5 → v0.2.8, goutils v0.1.13 → v0.1.16, oneauth v0.3.19 → v0.3.26.
- examples/agents: demokit and demokit/notebook v0.0.33 → v0.0.34, templar v0.1.0 → v0.1.4.
- examples/agents/copilot/web and tests/chat_element_rooms_e2e: massrelay v0.3.7 → v0.3.10.
- surfaces/web: `@panyam/mcpkit-rooms` → v0.8.25, `@panyam/tsappkit` and `@panyam/tsappkit-solid` → v0.7.46.

Full notes: [docs/releases/v0.5.0.md](docs/releases/v0.5.0.md)

## [v0.4.0] - 2026-11-29

Full notes in [docs/releases/v0.4.0.md](docs/releases/v0.4.0.md).

### Removed
- `eval.Price`. `eval.Prices` maps a model name to a `connection.Price` (`Input`, `CachedInput`, `Output`), and `connection.Price.Cost` prices every row, so cached input is counted (PR 382).

### Added
- `ProviderRequest.Effort` and `GenerationParams.Effort` set thinking per call, and `Capabilities.Effort` lists the levels a provider sends (PR 404).
- Gemini 3 thought signatures go back with their tool calls, and `OpenAIConfig.ThoughtSignatures` and `LateSystemAsUser` are set for gemini connections (PRs 381, 396).
- `host.App.Settle` and `EventInjectionPolicy.DrainCritical` (PRs 382, 396).
- `ext/exec`'s `CheckSpec` runs operator checks after a write and reports only the lines it added (PR 412).
- `eval`'s `Suite.Repeats`, `StepReport.Resolved`, `Setup.Spent`, `Result.Conversation`, `CaseReport.UserUsage`, `Driver`, and `longmemeval.DatasetAdapter.Judge` (PRs 382, 396, 399, 406, 407, 414).
- The copilot, research, memory and analyst agents, and harder codeq, codefix and support evals (PRs 382, 384, 396, 401, 406, 407, 409, 412, 414).

### Fixed
- Gemini's parallel streamed tool calls stay apart (PR 381).
- A critical event reaches a trigger's turn while it runs, and `Close` stops trigger turns before closing extensions (PR 402).

## [v0.3.10] - 2026-11-25

Full notes in [docs/releases/v0.3.10.md](docs/releases/v0.3.10.md).

### Added
- `Usage.ReasoningTokens`: the thinking part of the output, from OpenAI and Responses usage details, counted from llama.cpp's reasoning chunks, and taken from the gap in Gemini's `total_tokens` (PRs 376, 379).
- `Usage.Add` and `Usage.Sub`; `connection.Row.TokensReasoning`; `eval.SuiteReport.ReasoningTokens` and `ReasoningPerCorrect`, with a `reasoning/correct` ladder column (PR 376).
- `reasoningEffort` is sent as `reasoning_effort` on the plain OpenAI wire (PR 379).
- `eval.Rows`, `CaseReport.Answer` and `Suite.OnCase`; the codeq and codefix agents, `make profiles`, `make chat-agent` and `make walk-agent` (PRs 366, 367, 368, 370, 372, 373).
- `eval.ModelUser` plays a scenario's customer from a goal, and `examples/agents/support` is a customer-support agent built on it (PR 378).

### Fixed
- Gemini's thinking now counts as output, so its cost is no longer undercounted (PR 379).
- `eval`'s case usage keeps cached tokens (PR 376).

## [v0.3.9] - 2026-11-25

Full notes in [docs/releases/v0.3.9.md](docs/releases/v0.3.9.md).

### Added
- `OpenAIConfig.TextToolCalls`: read tool calls a model writes as text, in a fence, in `<tool_call>` tags or as the whole reply. llama.cpp turns it on (PR 360).
- llama.cpp and Ollama cap each reply at `DefaultLocalMaxTokens` (4096) unless the request or connection sets one. `LlamaCppConfig.MaxTokens`, `OllamaConfig.MaxTokens` and `OpenAIConfig.MaxTokens` set it, and a connection's `maxTokens` reaches both (PR 361).
- `eval.Ladder`, `LadderReport.Table()` and `SuiteReport.TimePerCorrect`, with `make exercise-agents` and the `calc` ladder (PR 363).

### Fixed
- The ladder table shows a cheap model's cost to two significant figures, and `PROFILE=~/...` expands (PR 364).

## [v0.3.8] - 2026-11-25

Full notes in [docs/releases/v0.3.8.md](docs/releases/v0.3.8.md).

### Added
- `connection`: a package with the connection-to-provider builder (`Config`, `Price`, `Build`, `Types`, `BuildEmbedder`). It needs only the root module, so building providers from a profile no longer imports host (PR 357).
- `connection.Row`, `Router` and `TableRouter`: per-tag profile rows and a router that orders connections by pass rate less a cost knob (PR 358).

### Changed
- host's connection types are aliases of the `connection` types, and its builders call into it. Builder errors start `connection:` (PR 357).

### Fixed
- `BuildEmbedder` sends a key set on `APIKey`, as the chat builder does (PR 357).
- `ext/exec`: a command that starts a daemon returns rather than waiting past its timeout (PR 346).

## [v0.3.7] - 2026-11-24

Full notes in [docs/releases/v0.3.7.md](docs/releases/v0.3.7.md).

### Fixed
- `eval/longmemeval`: `DatasetAdapter.Load` accepts the released oracle file, whose counting answers are JSON integers. A number decodes as its literal text (PR 344).

## [v0.3.6] - 2026-11-24

Full notes in [docs/releases/v0.3.6.md](docs/releases/v0.3.6.md).

### Added
- `eval/longmemeval`: `SessionMemory`, `Session` and `MemoryArm`, a shared shape for grading a memory design on LongMemEval (PR 340).

### Changed
- LongMemEval memory mode runs through `MemoryArm`. Seeding the store now counts as setup time (PR 340).
- Go toolchain 1.27.4 in every module, OpenTelemetry exporters v1.47.0 in `surfaces/chat`, and go.mod files synced with mcpkit v0.8.21 (PR 332, PR 336).
- Weekly govulncheck in CI (PR 332). `surfaces/web/web` uses pnpm (PR 333).

## [v0.3.5] - 2026-11-09

Full notes in [docs/releases/v0.3.5.md](docs/releases/v0.3.5.md).

### Added
- `CollapseStuckSteps`: a stuck policy that sends the next call a view with repeated steps removed, keeping the record whole (PR 331).
- `presets.GraphQuery.FirstStuck`: a policy for the stuck detector's first finding, run before the note (PR 331).
- `ConnectionConfig.Price` and `ConnectionConfig.Cost`: a connection's price per million tokens and the cost of one call (PR 328).
- `agentchat exec --json` writes `run-start`, a `cost` frame per model call, and a `summary` frame on every exit. `examples/benchmark` holds three model arms (PR 328).

### Changed
- An empty `GraphQuery.StuckNote` adds no message (PR 331).
- `agentchat exec` exits 5 when the model connection or an MCP server can't start, where it used to answer without that server's tools (PR 328).

## [v0.3.4] - 2026-11-09

Full notes in [docs/releases/v0.3.4.md](docs/releases/v0.3.4.md).

### Added
- `presets.GraphQuery`: a `RunnerConfig` for a graph-query agent from the host's parts, with `GraphQueryTuning` for its numbers and `Replace` and `Remove` for its stages (PR 326).

### Changed
- mcpkit v0.8.20 across every module (PR 326).

## [v0.3.3] - 2026-11-09

Full notes in [docs/releases/v0.3.3.md](docs/releases/v0.3.3.md).

### Added
- `EventConfig.Arguments`: subscription arguments for `events/stream`, with one subscription per name and arguments (PR 322).
- `ServerConfig.OnConnect`: setup tool calls before a server's streams open, rerun before a dropped stream reopens (PR 322).
- `App.Deliver`: in-process events into the same injection and triggers as streamed ones. `IncomingEvent.Subscription` names an event's stream (PR 322).
- `<chakra-chat>`: an embeddable chat element served at `/static/chakra-chat.js`, plus CORS in agentweb for the origins it allows (PR 323).
- `<chakra-chat room-join>`: page tools through a relay room, a consent switch, and the `ask_yes_no` and `ask_choice` prompt tools (PR 325).

### Changed
- Background task completion goes through `App.Deliver`, so its result can reach the model one turn later than before (PR 322).
- mcpkit v0.8.19 across every module (PRs 322 and 325).

## [v0.3.2] - 2026-11-09

Full notes in [docs/releases/v0.3.2.md](docs/releases/v0.3.2.md).

### Added
- `FreeResult`: a tool answer the model reads as a result, which costs no step under the free-refusal rule. `AddFunc` and `AddAsyncFunc` handlers can return it, `DenyTool` or `DenyToolFree` themselves (PR 321).
- `NewRepeatCache`: a tool middleware that answers a repeated idempotent call with the turn's first answer, for free (PR 321).
- `NewSlotsWith` and `SlotsConfig`: the slots' opening line, and sending them as a user message (PR 321).
- `RetrievalInfo.Block`: the retrieval stage's injected text, on `EventRetrieved` (PR 321).
- `Capabilities.Sendable`: the penalty kinds a provider takes, with the rest dropped (PR 321).

### Changed
- 16 names in `host`, `surfaces`, `surfaces/web`, `ext/lsp` and `ext/exec` that nothing outside their package used are unexported (PR 309). The release notes list them.

### Fixed
- `tbench-lock.sh` claims its lock with an exclusive create of the pid file, since uutils `mkdir` let two racing callers both win (PR 311).

## [v0.3.1] - 2026-11-08

Full notes in [docs/releases/v0.3.1.md](docs/releases/v0.3.1.md).

### Added
- `agent.Slots`: named state slots shown after the history on every call and kept out of compaction, with `write_slot`, `EventSlot` and `RestoreSlots`. `update_plan` can write the plan slot (PR 307).
- `StuckConfig.Window` and `WindowRepeats`: the stuck detector's `window` pattern, for cycles of three or more actions (PR 303).
- `NewRetrievalStage` and `Retriever`: context gathered before a turn's first call, within one token budget (PR 290).
- Free refusals: `DenyToolFree` and a free turn-end `Continue` don't use up a step, capped by `RunnerConfig.MaxFreeRefusals` (PR 292).
- `provider/anthropic`, a new module on the official Anthropic SDK with prompt caching (PR 288), which also sends thinking back while the history before it is unchanged (PR 293). `host.ConnectionTypes` and `agent.ToolNames` (PR 288).
- `host.SlotsExtension`, `NewPlanSlotExtension` and `RunRestorer`, plus `"slots"` in the workspace file. The coding profile and Terminal-Bench turn on the plan and a facts slot (PR 307).
- The Terminal-Bench matrix on GitHub Pages (PR 304). `tbench-stale` runs one batch at a time and counts other checkouts' jobs, and ingest waits for a job to finish (PRs 291, 294, 297).

### Changed
- The no-SDK `AnthropicProvider` sends a `ResponseSchema` as `output_config.format`, in place of a forced synthetic tool (PR 293).

### Fixed
- The host declares the agents extension on server clients, which mcpkit v0.8.17 servers require for `agents/list` (PR 305).
- Every module requires mcpkit v0.8.17 (PRs 302, 306).

## [v0.3.0] - 2026-11-06

Full notes in [docs/releases/v0.3.0.md](docs/releases/v0.3.0.md).

### Breaking
- The root package's 14 `Default*` consts and `SpawnStatus` are unexported. Leave a field zero to get its default, which its doc comment gives (PR 272).
- `ext/files` unexports its edit and patch engines, `HashLen`, `DefaultListLimit` and `DefaultSearchLimit`. The tools don't change (PR 272).
- `ErrTurnStopped`'s message is now "agent: turn stopped". `errors.Is` is unaffected (PR 284).

### Added
- `GenerationParams.Penalties`: repeat, frequency and presence penalties and DRY, with `Capabilities.Penalties` and `CanPenalize`. llama.cpp sends all four kinds, and OpenAI and Ollama send frequency and presence. An unsupported kind is refused before the request leaves (PR 283).
- `NewStuckDetector`: a step stage that finds a repeat, an alternation or the same error at the end of a turn, emits `EventStuck`, and runs a policy. A host key reads text-action steps too (PR 284).
- Step stages get `StepInfo.Turn`, `StepInfo.Emit` and `StepView.Generation`, and can stop a turn with `ErrTurnStopped` (PR 284).
- The coding profile runs the stuck detector, with a key that ignores timings (PR 284).
- `EventStep` on every model call, so a killed turn's usage still shows (PR 269).
- `ConnectionConfig.MaxTokens` for Anthropic connections (PR 275).
- Offloaded tool results go in the session store whatever turned offload on, and `surfaces.ToolResultStoreFromSpec` (PR 270).
- `make api-report` and `make api-update` (PR 268).
- Terminal-Bench: a quota check, reference pricing and `tbench-ref` (PR 271), Claude models (PR 275), `TB_SETUP_TIMEOUT` (PR 286), and `make mission-tbench` (PRs 273, 263).

## [v0.2.9] - 2026-11-04

### Added
- Runner: a request stage sets the grammar for one call through `StepView.Guided`. It starts as the turn's `ResponseGuided`, a request stage may replace or clear it, and the next step starts from the turn's grammar again. A step with no tools sends it. A step that offers tools finalizes under its own grammar, and a cleared one skips the finalize. A stage's grammar is checked against the provider that sends it before the call (PR 260).
- `examples/terminal-bench`: `scripts/tbench_matrix.py` keeps a task by setup matrix of the last runs, and runs only the stale cells (PR 261).

### Changed
- Runner: a session or turn stage that changes `StepView.Guided` fails the turn. A stage that returns a `StepView` built from scratch, rather than the one it was given, now clears that call's grammar (PR 260).
- Runner: the error for a routed provider that can't guide now reads "step N's grammar (the step is routed to ...)". It still wraps `ErrUnsupportedParam` (PR 260).

## [v0.2.8] - 2026-11-03

### Added
- `ext/exec`: a later session lists, tails and kills the detached processes an earlier session started in the same workspace. A registry under `$XDG_STATE_HOME/chakra/detached/` records each one with its pid start time, so a reused pid isn't mistaken for it. `ProcessConfig.StateDir` moves the registry, and a detached process's exit code reaches the registry when it ends (PR 254).
- `ext/agentsmd`: an `@name` mention in a message loads that rule. `Profile.GlobalRules` reads a user rule folder, and the `claude` preset reads `~/.claude/rules`. `Profile.NestedRules` reads rule folders under subdirectories, and the `cursor` preset reads nested `.cursor/rules`. A rule edited mid-session reaches the model in the next turn's changes notice (PR 255).
- agentweb: coding sessions persist in the session store like chat ones. `--coding-state` holds a folder per session, closing a session removes its folder when no store is set, and the roster names each session's kind. `web.Profile` gains `Close`, `coding.Profile` gains `RunStore`, and `WebSession` gains `profile` and `path` (PR 256).
- agentweb: coding sessions get the header model picker (PR 256).

### Fixed
- `ext/exec`: polling a detached process no longer panics on its output buffer (PR 254).
- agentweb: `/code/` works under `--session-store` (PR 256).

## [v0.2.7] - 2026-11-03

### Added
- `host`: an extension contributes turn-end hooks through `Extension.TurnEndHooks`, and the main agent's Runner runs them. `BaseExtension` returns none (PR 253).
- `agentchat exec` exits 4 when a turn-end hook stops the turn (PR 253).

### Changed
- Breaking: `host.Extension` gains `TurnEndHooks() []agent.TurnEndHook`. An extension that embeds `BaseExtension` needs no change (PR 253).
- `host`: a turn that ends with `agent.ErrTurnStopped` keeps its messages in history and the run store, with the refused answer last, as a step-capped turn does (PR 253).

## [v0.2.6] - 2026-11-03

### Added
- `eval`: `SuiteCase.Setup` runs once before a case's turns and returns the tools, instructions and history the run uses, plus what it spent. `CaseReport` gains `Usage`, `SetupUsage`, `Elapsed`, `SetupElapsed` and `Cost`. `Suite.Prices` prices tokens per model, and `SuiteReport.CostPerCorrect` and `DimensionReport.CostPerPass` roll them up. An unpriced model leaves the cost unknown (PR 251).
- `eval/longmemeval`: `DatasetAdapter.Arm` prepares each instance for a memory layer that isn't a `MemoryStore`. `OfficialJudge` grades with LongMemEval's own prompt per question type, copied from upstream's `evaluate_qa.py` (PR 251).
- agentweb: `agentweb --coding <dir>` serves the coding agent at `/code/` beside chat, with one session manager and one Sessions panel. The coding profile moves into `surfaces/coding`, and `CreateSessionRequest` gains `profile` (PR 245).
- agentweb: a tty process's output is drawn in xterm.js at the pty's size. `ProcessOutput` carries `TTY`, `Cols` and `Rows` (PR 250).
- A tty process's terminal fits the view and takes keystrokes. `host.ProcessController` (`ResizeProcess`, `WriteProcess`) lets a surface resize a running process's pty and write to its input, and agentweb gains the `ResizeProcess` and `WriteProcess` RPCs. agentchat sizes each tty process to its own terminal. What the user types never reaches the model (PR 252).
- `ext/exec`: `exec_command` takes `detach: true` when `ProcessConfig.AllowDetach` is set, and the command keeps running after the session ends. Every detached call asks for approval (PR 237).
- `ext/agentsmd`: `Profile.Rules` reads rule folders such as `.cursor/rules` and `.claude/rules`, with always, glob and description triggers, and a `cursor` preset (PR 241).
- Skills: a skill's `allowed-tools` grants are listed in the `load_skill` ask. Approving the load approves them for the rest of the turn (PR 235).
- Terminal-Bench: chakra runs on the Responses API, `TB_EFFORT` pins reasoning effort for every agent, and `TB_SET=hard` picks eight hard tasks (PR 247).
- agentweb: a Playwright check for the header model picker, run in CI as `test-web-e2e` (PR 232).

### Changed
- `TurnResult.UsageByModel` counts a routed structured or guided turn's finalize call under the name a stage last gave a step on the configured provider. Before, it was counted under `""` (PR 229).
- `ext/exec` starts a tty at 120x30, where it used to be 0x0, and `done` waits up to 2s for a tty's output to drain, in place of a fixed 20ms (PR 250). A surface can then resize the tty (PR 252).
- Comments and markdown across the repo were rewritten so no sentence makes the reader wait (PRs 227, 230, 231, 233, 236, 238, 242).

### Fixed
- `ext/agentsmd`: a negative `Profile.MaxBytes` means no cap, as documented. Before, it loaded no instruction files at startup (PR 248).

## [v0.2.5] - 2026-11-03

### Added
- `TurnEndVerdict.Stop` ends the turn on the refused answer without another step. The turn returns an error wrapping the new `ErrTurnStopped` with the reason, and a partial `TurnResult` whose messages end with the refused answer (#222).
- `TurnEndVerdict.AsUser` sends a `Continue` note as a user message instead of a system note, for chat templates that reject a system message after the first (#222).
- `Consensus.Prior` counts answers the caller already has in the vote without redrawing them. They come first in `ConsensusResult.Draws`, marked `Prior`, and win ties (#222).
- Host: a connection's `"responseSchema": false` asks an OpenAI-wire provider for `json_object` and puts the schema in the system message, for servers like DeepSeek that answer 400 to `json_schema`. The Runner's validate-and-retry still holds the reply to the schema. The DeepSeek connections in the harness, dogfood and host-exercise configs set it (PR 226).
- agentchat: a routed turn prints a dim `↳ step N on <connection>` after each step, in both the line renderer and the notebook (PR 226).
- `surfaces/chat/README.md` documents the whole `connections` block (PR 226).

### Fixed
- The Responses provider's stream errors carry the server's code and message. OpenAI nests them under `error`, and a quota failure showed as `agent: stream error : ` (PR 221).

## [v0.2.4] - 2026-11-03

### Added
- Host: `"sampling": {"enabled": true}` answers servers' `sampling/createMessage` requests, asking the user first with the server, system prompt and messages shown (unless approval is `allow`). `connection`, `maxTokens` and `reviewResponse` pick the model, cap the reply and ask again before it goes back (PR 212).
- `ext/exec`: long-running processes. `ShellConfig.Processes` adds `exec_command`, `write_stdin`, `list_processes` and `kill_process`, with an optional pseudo-terminal (`tty: true`). Processes belong to the session, are capped per session and per output, and die with it (PR 213).
- `ext/exec`: per-domain network egress. `Config.Network` runs a local HTTP and SOCKS5 proxy that every command goes through, allowing listed hosts and, with `ask`, asking once per host per session (PR 217).
- `ext/exec`: a running process's output streams to surfaces as `process-output` events while it prints, shown live in agentweb's Tools panel and as `[p1]` lines in agentchat. The model's tool results are unchanged (PR 219).
- `StepView.Provider` and `StepView.ProviderName`: a request-scoped `StepStage` can send one model call to another provider, and name it. The next step starts back on `RunnerConfig.Provider`. A guided step checks the routed provider can send the constraint (#185).
- `EventStep`, with `Event.Model` and `Event.Usage`: one per named step, after its deltas. Steps no stage names emit none (#185).
- `TurnResult.UsageByModel`: the turn's usage split by step name, nil when no stage named a step (#185).
- Host: `connections.stepRoutes` and `StepRouteStage` route ranges of each turn's steps to other connections; unrouted steps stay on the active connection (#185).
- agentweb: a model picker in the header beside the model label, listing the session's connections; `GetStatusResponse` gains `providers` and `active_provider` (#185).
- Coding harness: `--route-to`, `--route-from` and `--route-model`, with tokens per model on the metrics line and in the parity table (#185).
- Host: MCP servers over stdio. `ServerConfig.Command` (with `args`, `dir`, `env`, `envPass` and `startupTimeoutSec`) launches a server that speaks MCP on stdin and stdout, in a clean environment that holds only `PATH`, `HOME` and what's named. A crash fails the call in flight as not available, and the next call starts a fresh process (#161).
- Host: `ServerConfig.CallTimeoutSec` ends a tool call on any server after that many seconds (#161).

## [v0.2.3] - 2026-11-03

### Added
- Runner: `TurnEnd` hooks, a hook point when the model answers without calling a tool. A hook accepts the answer or refuses it with a note, and the loop takes another step. With `ResponseSchema` or `ResponseGuided` set, hooks judge the constrained answer, with the model's free answer on `TurnEndInfo.Draft` (PRs 188, 210).
- Runner: `ResponseGuided` on `RunnerConfig` and `TurnRequest` holds a turn's answer to a grammar, regex or JSON schema the server enforces. A step with no tools carries it, and after a step with tools one constrained call with no tools writes the answer. `TurnEndInfo.Draft` and `TurnEndInfo.StructuredError` let hooks see the free answer and a document's validation errors (PR 210).
- `Consensus` draws a turn several times with seeds 0..n-1 and votes on a key the caller supplies, reporting the winner, agreement, whether the vote split, and whether the draws were seeded at all. Draws share the Runner's tree budget and report events as `DrawEvent` (PR 211).
- `NewResponsesProvider` for OpenAI's Responses API. It chains tool steps with `previous_response_id`, so a reasoning model keeps its reasoning between steps, and sends full history when the history no longer matches a stored response, saying why through `ResponsesConfig.OnFullHistory` (PR 198).
- `Capabilities.Temperature`: whether a provider expects its model to take a temperature. True on `OpenAIProvider` unless `OpenAIConfig.NoTemperature`, false on `ResponsesProvider` unless `ResponsesConfig.Temperature`, and false on Anthropic. It's advisory, and a set temperature is still forwarded (PR 207).
- `agent.PlanTool` (`update_plan`) and `EventPlan`, so a model can publish its plan and surfaces can show it. `host.NewPlanExtension()` and `"plan": true` in a workspace file turn it on (PRs 199, 206).
- `agentchat exec`: one headless task with `--json`, `--output-schema`, `--output-last-message` and exit codes that tell failures apart. The Runner now validates a structured answer against its schema, retries once with the errors, and reports `TurnResult.StructuredError` (PR 189).
- Host: `App.Submit` steers a running turn. Input sent mid-turn reaches the next model call, in agentweb, the TUI and notebook mode (PR 190).
- Host: skills from local folders (`.agents/skills`, `.claude/skills`, `~/.agents/skills`) join the skill catalog beside MCP-served ones (PR 192).
- Host: `Config.Roots` declares the workspace roots to MCP servers through `roots/list`, with `list_changed` from `App.SetRoots` on the session wire (PR 197).
- Host: `openai-responses` connection type with `reasoningEffort`, and `ConnectionConfig.Temperature` to override the temperature default per connection. Full-history notices arrive as `session-warn` events (PRs 198, 207).
- `ext/agentsmd` loads `AGENTS.md` and its relatives, with codex, claude and chakra presets (PR 183).
- `ext/files`: `apply_patch`, a multi-file patch tool in the `*** Begin Patch` format (PR 193).
- `ext/git`: read-only status, diffs against a base and log; opt-in commit, branch and worktree tools; a per-turn diff for `/diff`; and a review sub-agent that returns structured findings. The host gains `host.TurnEnder` and `host.SubAgentUser` (PRs 194, 196).
- Surfaces show the loaded instruction files and name the model in the status line, and agentweb can serve the coding agent (PR 186).
- `examples/terminal-bench`: chakra as a Harbor agent, `make tbench` and a side-by-side report against Codex (PR 204). `make coding-harness-parity` runs chakra over `openai-responses`, matching Codex's wire (PR 200).

### Fixed
- The OpenAI, Responses and Anthropic providers retry 429 and 5xx responses, waiting as long as the endpoint asks, instead of failing the turn on the first one (PR 208).
- The static Linux `agentchat` carries fallback root certificates for containers that have none (PR 208).
- With exec unconfined, the shell tool no longer offers escalation that headless `exec` would deny (PR 208).

## [v0.2.2] - 2026-11-03

### Added
- `NewLlamaCppProvider` and `NewOllamaProvider`, presets of `OpenAIProvider` for local servers. llama.cpp's sends grammars and JSON schemas in its dialect with `cache_prompt` on, and needs no model name. Ollama's sends a JSON schema as `response_format`, its only constraint, through the new `GuidedDialectOllama` (PR 182).
- `CapabilitiesOf(p)` and the optional `CapabilityReporter`: which guided kinds a provider can send and whether a seed. OpenAI, Anthropic, `FailoverProvider` and the thinking wrapper report them (PR 182).
- Host: a `llamacpp` connection type with an optional model, and `llamacpp` and `ollama` connections built through the presets (PR 182).

### Changed
- An `ollama` connection now sends a `Guided` JSON schema rather than refusing it. Requests without one are unchanged (PR 182).

## [v0.2.1] - 2026-11-02

### Added
- `Usage.CachedInputTokens`, the part of `InputTokens` a server's prompt cache served. Read from `prompt_tokens_details.cached_tokens` (OpenAI, llama.cpp), llama.cpp's `timings.cache_n` on older builds, and Anthropic's `cache_read_input_tokens`. The Runner sums it per turn (PR 176).

### Changed
- On AnthropicProvider, `Usage.InputTokens` now includes cache reads and writes, so it means the whole prompt on both providers. Nothing changes today, since chakra sends no `cache_control` (PR 176).

### Fixed
- The v0.2.0 commit tracked a built `examples/coding-harness` binary, which failed the CI gates. It is untracked and ignored. Module zips were unaffected (PR 177).

## [v0.2.0] - 2026-11-02

Full notes in [docs/releases/v0.2.0.md](docs/releases/v0.2.0.md).

### Breaking
- `AgentSourceConfig.InputSchema` and `AsyncAgentSourceConfig.InputSchema` are `core.RawJSON`, no longer `json.RawMessage`. Wrap with `core.NewRawJSON(raw)` (PR 48).
- `AddFunc` / `AddAsyncFunc` take a trailing `opts ...FuncOption`. Calls compile unchanged (PR 100).

### Added
- Per-request seed, guided decoding (llama.cpp, vLLM) and `OpenAIConfig.ExtraBody`, with `ErrUnsupportedParam` for parameters a provider can't honor (PR 170).
- A step chain before every model call, carrying compaction and the step budget (PR 128).
- Host: server instructions in the system prompt, input rewriting by extensions, fresh server-advertised agents, event hints, stateless `list_changed`, a skills catalog (PRs 101, 107, 63, 135, 138, 136).
- Extensions: `delete_file`, per-hunk edit approval, `run_test_one`, a repo map without opening files, turn-by-turn `/undo` (PRs 118, 123, 94, 133, 103).
- agentweb: bring-your-own-key sessions, phone layout, App Engine deployment (PRs 168, 167, 166).
- `make coding-harness-exercise` and `make host-exercise` (PRs 173, 115).

### Fixed
- Invalid JSON tool arguments no longer break encoding (PR 120). A step-capped turn keeps its messages (PR 119). `/undo` across directories and restarts (PR 72). Checkpoint restore keeps file modes (PR 132).

## [v0.1.0] - 2026-08-21

First release after the move out of mcpkit. Tag only, with no notes.
