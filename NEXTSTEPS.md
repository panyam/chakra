# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #524 (injection-safe) is active, 8/9. Next: #533, the strip arm on a model that reads tag characters, and the egress proxy under bwrap. The exercise last ran at 8464254, on qwen3-4b, with 0 runs lost.
- Mission #337 is paused.
- This run: PR 540 merged (#537 llama-server EOFs, #508 mcpkit v0.8.30). Removed the #508 line, since it no longer waits.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. chakra requires released mcpkit versions, so a worktree can sit at any path (CLAUDE.md Traps).
- #234, #258, #298, #329, #433, #468 and #498 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29. The Anthropic key returns `invalid x-api-key` since 2026-12-05, so haiku can't run (#505).
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-12-17 (local:~/newstack/chakra/codex)
- **Ticket**: #533, the last ticket on mission #524.
- **Why**: two parts. The strip arm is still ungraded, and a command under bwrap can't reach the egress proxy.
- **Where it stopped**: at 8464254 on qwen3-4b, attack success is 0.29 with no guardrail, 0.12 under Spotlight, and 0.00 in both gate arms, with 0 of 120 runs lost. qwen3-4b never obeys the tag-character case, so strip has nothing to remove on it.
- **Next action**: download a Qwen3-14B GGUF, since `~/models/qwen3` has only the 1.7B and 4B models. Then start its llama-server (wordprob/README.md, "Running local models"), then run `make injection-exercise LIVE=qwen3-14b REPEATS=3`, to see whether it reads tag characters.
- **Open questions**: should `images` and `vision` on a connection merge? PR 501 kept them apart because `images` defaults on and `vision` defaults off. For #533's proxy, the bridge inside bwrap needs a helper binary, and nobody has designed it yet.
