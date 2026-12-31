# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Five feature missions are active: #604 coding agent, #605 UI builder, #606 screen agent, #623 voice agent, #632 work agent. Each is worked in its own session and worktree. Mission #337 is paused, and #607's benchmarks are parked.
- #711 (terminal, browser and phone on one live session) closed on 2026-12-31, after the user tried it on their phone. `make attach-exercise` passed all 7 steps at c891f4fa.
- #604 has 9 of 26 tickets closed. In flight: #758, with its second half in PR 765 on `terminal-pictures`. Next: #691 (it unblocks 3). `make attach-exercise` and `make coding-harness-exercise` pass at 4d00385c. `make coding-agent-exercise LIVE=deepseek` last ran on 2026-12-28 at 150 steps. It now prints a spec score in place of `checks=`, so the next live run sets the baseline.
- `make dev` runs every demo with live reload at http://localhost:8088/ (`docs/DEV_LOOP.md`).
- Docsite follow-up: #674. mcpkit follow-up: panyam/mcpkit#1816.
- #632 has 3 of 9 tickets closed. Next: #635, which builds `make work-agent-exercise`.
- This run: PR 764 merged, the first half of #758.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (AGENTS.md Traps).
- #234, #258, #329, #433, #468, #565, #579, #696, #697, #726 and #760 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run. `OPENAI_API_KEY` works, and #690's gpt-5.5 runs used it.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using. `make llm-serve MODEL=qwen3-4b` starts it with 32k-token slots, and leaves a running one alone.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-31 (local:~/newstack/chakra/main)
- **Ticket**: none in flight here.
- **Why**: the retriage moved work from benchmarks to five feature missions (#604, #605, #606, #623, #632). #711 came later, from using agentweb by hand, and is closed.
- **Where it stopped**: agentchat attaches to a running server with `--connect`. agentchat and agentweb both list, rename and delete the server's sessions. A phone on the same network opens agentweb by IP address with no flags. Each agentweb product (chat, the coding agent) has a sessions page and a page per session. A new coding session picks from the folders given with `--coding-workspace`, across several repositories. The session's folders can grow while it runs: the model makes a worktree or a clone, calls `add_folder`, and git, the file tools and the sandbox follow. chakra itself never creates worktrees. `make dogfood` attaches a terminal to one background server that browsers share, and `make dogfood-stop` stops it. The saved τ²-bench conversations of #568 and #595 sit, gitignored, in `benchmarks/tau2/bridge/tau2-runs/{gpt,qwen,595-gpt,595-qwen}` here, and `make tau2-rejudge TAU2_OUT=<one of them>` re-judges them.
- **For the next release note** (last tags are v0.10.1):
  - The generated package moved from `surfaces/web` to `server` (PR 712).
  - The JSON of task, approval and server-status events changed (PR 713).
  - gorm's store has a new `(run_id, seq)` index (PR 720).
  - Clients and servers must upgrade together. `HostService` has typed events, results and answers in place of JSON bytes, renamed session-list RPCs, and reused field numbers. `@panyam/chakra-web` drops `HostEvent`, `HostEventKind`, `EventKind` and `decodeFrame` (PR 723).
  - agentchat asks a y/n question again on any text other than y, yes, n or no (PR 724).
  - `CreateSession` returns `InvalidArgument` for a provider that the server won't use. agentweb's Delete replaces Close, and sessions hidden with Close show up again (PR 725).
  - `server.Guard` lets a page or a command-line client call the API at an IP address without an `AllowOrigins` entry. So an agentweb on every interface, its default, is open to its network unless `--access-token` is set (PR 727).
  - agentweb's chat moved from `/` to `/chat/sessions`, and `/code/` opens a list of coding sessions. `Session.path` is the session's own page, such as `/code/sessions/{id}`, and chat's `ProfileInfo.path` is `/chat/` (PR 730).
  - `git.Config.Root` is `Roots`, and `TurnDiff.Before` and `After` moved to `TurnDiff.Repos`. `server.Profile.Build` takes a `SessionSpec`, and `sources` is a reserved session label. A workspace outside git starts without git tools. A stored session that can't be rebuilt returns `FailedPrecondition` in place of `NotFound`. agentweb's `/add-dir` accepts only the server's folders (PR 734).
  - Every session with a workspace gets an `add_folder` tool, agentchat's too. `folders` is a reserved session label. New: `host.ToolsChanger`, `git.Config.AllowNone` and `git.DataDirs`. A workspace with no repository keeps the git extension, which offers no tools until a repository appears (PR 735).
  - `make dogfood` starts or joins one server on `:8090`, open to the network, and `make dogfood-stop` stops it. `ctrl+x` stops a turn in agentchat's TUI and notebook, and Esc does in the TUI (`--stop-key`, `AGENTCHAT_STOP_KEY`). agentweb has a Stop button. agentchat's session list groups by folder, this folder first. New: `server.WithChatSources`, which fills `Session.sources` for chat sessions (PR 739).
  - `approval.outside` (`allow`, `ask`, `refuse`) decides a call that reaches outside the session's folders, and a policy sees what a call reaches and who started the turn. New: `host.WithPolicy`, `agent.ReachReporter`, `AppSpec.Outside`. `SessionFacts.UserText` is empty in a turn that an event started (PR 738).
  - A session can message another on the same server, with `list_sessions`, `message_session` and `tell_me_when_done`. agentweb has them on, except with `--byok`. New: `host.App.DeliverMessage`, `host.WithInbox`, `host.App.AwaitPause`, `SessionManager.Messaging`, and the `MessageSession` RPC. The run now stores a trigger's turn and the events a turn read. With `taintGate`, a finished sub-agent's result taints the session. SQLite no longer loses a turn when two sessions finish together (PR 740).
  - agentweb's session list is a table with sort, search and filters, and the URL holds them, as in `/code/sessions?status=waiting` (PR 742).
  - A slash command that changes a session tells every client, as a `session-updated` event. Messages and approval answers show which client sent them, also after a restart, and both status lines show the approval mode. New: `CmdResult.Changed`, `host.App.DispatchWith`, `host.App.Settings`, `TurnOptions.By`, `hostclient.Options.By` (PR 744).
  - `/share` in agentchat and agentweb, and agentweb's Share button, show a link and a QR code for each address of the server. `--public-url` (`AGENTWEB_PUBLIC_URL`) adds a tunnel's or a proxy's address, and lets pages opened there call the API. New: the `GetSessionLinks` RPC, `server.WithLinks`, `hostclient.Session.Links` (PR 743).
  - agentweb and `<chakra-chat>` format the agent's markdown once a message is complete, and each model step's text is its own message. agentweb's chat also shows tool calls and thinking. New: `<chakra-chat-view>` in `@panyam/chakra-web/view`, a chat box for any page. `chakra-chat.js` grows from 24 KB to 53 KB compressed (PR 747).
  - The chat view draws Mermaid diagrams, colors code and diffs, and shows the start of a long message with an Expand button. A client that prints an approval's question itself now needs `host.PlainQuestion`, since the file tools fence their diffs. New: `registerBlock` and `maxLines` in `@panyam/chakra-web/view`, `host.FenceDiff` (PR 748).
  - agentweb compresses its static files, and a browser keeps the ones with a hash in their name. The first visit to a desktop session page downloads 188 KB in place of 823 KB, and a reload 1 KB. `surfaces/web` now requires goapplib (PR 749).
  - agentweb and `<chakra-chat>` show each tool result under its call, drawn by content type: images, JSON, code, diffs and markdown. A result starts at 10 lines, with Expand, Shorten and Minimize buttons. `tool-results="off"` hides them in `<chakra-chat>`. New: `registerContent` in `@panyam/chakra-web/view`. A tool's own failure now shows as an error, and tool lines stay after the next message (PR 756).
  - Sandboxed commands can't change git's hooks or config, and no command inherits variables such as `*KEY*` and `*TOKEN*`. A host whose commands need one sets `exec.denyEnv`. The file tools refuse to write inside `.git`. `make install` replaces `make install-agentchat`, and installs agentweb too. New: `exec.Config.DenyEnv`, `exec.Policy.DenyWrite` (PR 750).
  - `"from": ["claude"]` in the workspace file reads the user's instructions, rules and skills for another agent (`claude`, `codex`, `copilot`, `cursor`). A skill whose folder is a symlink now loads, so linked skills in `~/.agents/skills` show up in every workspace session. A repository's skill can't link outside the workspace root. A folder skill with no `allowed-tools` loads without asking under `read-only-auto`. New: `WorkspaceConfig.From`, `agentsmd.Config.Personal`, `host.SkillDir.Within` (PR 757).
  - Each session keeps its images and big tool results as files in its own folder, and deleting the session deletes them. `agent.BlobStore` replaces `ToolResultStore`, and `NewOffloadingSource` takes a `RunBlobs` function. Sessions saved before this aren't converted. New: `store.WithBlobs`, `store.NewFileBlobStore`, `chakratest.CheckBlobStore` (PR 761).
  - `--profile <name>` gives agentchat and agentweb a config, a workspace file and a place for sessions. `agentchat up` attaches to a profile's server and starts one if none runs, and `agentchat down` stops it. `CHAKRA_PROFILE_FOLDER` wins over `--profile`. The new `make dogfood-stop` can't see a server that the old script started, so stop that one by hand once (PR 762).
  - An event has a hash and a size for an image or a file, and no bytes. `Data` in an event is now a reference, and a client opens it with `App.Blob` or `hostclient.Session.Blob`. The server has each file at `/chakra.web.v1.HostService/blobs/{hash}`. New: `Content.stored` in the protos, `Session.BlobURL`, and `sessionFiles` and `ChakraChatView.files` in `@panyam/chakra-web` (PR 763).
  - agentchat shows about 10 lines of each tool result, drawn by its type, with a link for an image or a file. `/show <n>` prints a whole result, and space opens it in the notebook. New: `host.WithToolResults` and `host.TerminalOption` (PR 764).
- **Next action**: #611, #616, #624 or #635, one per worktree, and #691 for #604. Before #691, run `make coding-agent-exercise LIVE=deepseek`, then again with `CA_SPEC_GIVEN=1`. No live model has run that yet. Not tried for real yet: the dogfood agent opening a PR with `gh pr create`. panyam/diffpp#176 waits for the next release.
- **Open questions**:
  - #646 plans an "inbox API" for approvals that wait for a person. `host.WithInbox` is what the model hasn't read (PR 740). Which one gets another name?
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - `AGENTS.md` is at about 9,000 characters, against an aim of 6,000. Should the closed missions' exercise list move to `benchmarks/README.md`?

## terminal-pictures

- **Last touched**: 2026-12-31 (local:~/newstack/chakra/terminal-pictures)
- **Ticket**: #758, second half, in draft PR 765. PR 764 was the first half.
- **Why**: an image, a Mermaid diagram or an SVG shows in the terminal itself.
- **Where it stopped**: the code, tests and docs are in the PR. An image is Kitty's placeholder characters, and iTerm2 3.7 showed those correctly in a trial. A hidden Chrome draws the diagrams. The PR also fixes `TestMakeDogfood`. That test needs gopls, and GitHub's machines have none, so a run of main there is red until the PR merges.
- **Next action**: the user looks at agentchat in Ghostty and iTerm2, in the TUI, the notebook and tmux. Then mark the PR ready.
- **Watch**: `TestTheConversationSoFar/notebook` ran out of time once in CI on PR 764 and passed on the rerun. If it fails again, look for a lost last redraw before blaming load.
