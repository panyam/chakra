# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- Six feature missions are active: #604 coding agent, #605 UI builder, #606 screen agent, #623 voice agent, #632 work agent, #711 attach (terminal, browser and phone on one live session). Each is worked in its own session and worktree. Mission #337 is paused, and #607's benchmarks are parked.
- #711 has 12 of 17 tickets closed. Next: #706, then #707. `make attach-exercise` last ran on 2026-12-30 at 376b962b, and all 6 steps pass with agentchat and with `ATTACH_CLIENTS=go`.
- #604 has 5 of 22 tickets closed. Next: #687. `make coding-harness-exercise` matches its expected results at 376b962b. `make coding-agent-exercise LIVE=deepseek` last ran on 2026-12-28 at 150 steps (21/34 checks, gpt-5.5 28/34).
- `make dev` runs every demo with live reload at http://localhost:8088/ (`docs/DEV_LOOP.md`).
- Docsite follow-up: #674. mcpkit follow-up: panyam/mcpkit#1816.
- This run: PR 735 merged and closed #732. #736 (sessions message each other) and #737 (a call outside what the session was given can ask first) are new, and #522 is narrower.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #329, #433, #468, #565, #579, #696, #697 and #726 are `waiting` on the trigger each issue names.
- Live runs load `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key has used Google's billed tier since 2026-11-29. Since 2026-12-05 the Anthropic key gets `invalid x-api-key`, so haiku can't run. `OPENAI_API_KEY` works, and #690's gpt-5.5 runs used it.
- Every session's qwen3-4b live runs share one llama-server on :8092. Don't stop a server another session's run is using. `make llm-serve MODEL=qwen3-4b` starts it with 32k-token slots, and leaves a running one alone.
- `gh pr merge --delete-branch` run from the main checkout also removes the PR's worktree, and any gitignored run output inside it. Point `TAU2_OUT` and other run folders outside the worktree, or copy them out before merging.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, and label the ticket `in-progress` so `queue.sh` skips it. Drafts count: PR 548 covered #544 before a second session branched for it.

## main

- **Last touched**: 2026-12-30 (local:~/newstack/chakra/main)
- **Ticket**: none in flight here.
- **Why**: the retriage moved work from benchmarks to five feature missions (#604, #605, #606, #623, #632). #711 came later, from using agentweb by hand.
- **Where it stopped**: agentchat attaches to a running server with `--connect`. agentchat and agentweb both list, rename and delete the server's sessions. A phone on the same network opens agentweb by IP address with no flags. Each agentweb product (chat, the coding agent) has a sessions page and a page per session. A new coding session picks from the folders given with `--coding-workspace`, across several repositories. The session's folders can grow while it runs: the model makes a worktree or a clone, calls `add_folder`, and git, the file tools and the sandbox follow. chakra itself never creates worktrees. The saved τ²-bench conversations of #568 and #595 sit, gitignored, in `benchmarks/tau2/bridge/tau2-runs/{gpt,qwen,595-gpt,595-qwen}` here, and `make tau2-rejudge TAU2_OUT=<one of them>` re-judges them.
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
- **Next action**: for #711, #706 (one server for the terminal and the browser) or #710 (a link and QR code). For the other missions, #611, #616, #624 or #635, one per worktree, and #687 for #604.
- **Open questions**:
  - Which key stops a running turn in agentchat's TUI and notebook? Ctrl-C quits, and with `--connect` the turn goes on. Leaning: Esc in the TUI. The notebook uses Esc for its modes, so it needs another key. Noted on #706.
  - Should `ext/policy/cedar` validate policies against a Cedar schema at load time? cedar-go has an experimental validator in `x/exp/schema/validate`. Not filed yet.
  - Which sessions may message each other, and does a message wake an idle one (#736)? Leaning: any session on the server, and yes unless the product says to wait.
  - `CLAUDE.md` is at about 9,000 characters, against an aim of 6,000. Should the closed missions' exercise list move to `benchmarks/README.md`?
