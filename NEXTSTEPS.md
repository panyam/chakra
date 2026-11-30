# Next steps

Where each line of work left off. Work items live in GitHub issues; this file points at them.
/checkpoint maintains it, with one thread per branch, and prunes a thread when its branch merges.

## At a glance

- main — mission #349 (28/32) — #411 is in flight as PR 432 (feat/checks-411), so the next free ticket is #413, then #416 and #430. Exercise last ran at 9842a1e after PR 431, and every ladder climbs.
- Missions #337 and #142 are paused. #142's next ready ticket is #315.
- This run: PR 431 merged and closed #420 (Runner `TurnStart`) and #428 (tool descriptions now reach the model). Closed PR 429, which duplicated PRs 421, 422, 426 and 427 from another session. `queue.sh` showed nothing in progress elsewhere both times, though PR 432 was open.

## Across threads

- The checkout lives at `~/newstack/chakra/<branch>`. Every go.mod replaces mcpkit with a relative path, so worktrees go at `~/newstack/chakra/<name>` (CLAUDE.md Traps).
- #234, #258, #298, #329 and #419 are `waiting` on the trigger each issue names.
- Live runs source `~/personal/envvars` for `GEMINI_API_KEY` and `ANTHROPIC_API_KEY`. The Gemini key is on the paid tier since 2026-11-29.
- Other sessions take mission tickets in parallel. Before starting one, check `gh pr list --search <n>` and `git log HEAD..origin/main`, since `queue.sh` missed PR 432 for #411.

## main

- **Last touched**: 2026-11-30 (local:~/newstack/chakra/codex)
- **Ticket**: mission #349. #411 has PR 432 open. Free: #413, #416, #430.
- **Why**: each agent in `examples/agents/` should show what each step changes on its eval, on a live model.
- **Where it stopped**: PR 431 merged. Before it, 21 tool-argument descriptions in six agents never reached the model (NOTES.md, "A tool's argument descriptions"). So every README live table predates them. After it, research on Flash-Lite made no `source: google` searches, against 26 in three runs before. BIRD on Flash-Lite read 5, 15, 14, 17, 18, 19 (PR 431's comment). No earlier Flash-Lite run of main's BIRD ladder exists to compare it with.
- **Next action**: post the tables from one Flash-Lite run each on PR 431, from research (`make exercise LIVE=gemini-flash-lite`) and analyst (`make exercise LADDER=bird MODELS=gemini-flash-lite,sonnet`). This session's runs were still going at checkpoint. Rerun them if their tables never reached the PR.
- **Open questions**: should every agent's README table be rerun now that the model sees its tools' argument descriptions? It's about a day of live runs. Leaning: rerun the agents whose tools take enumerated or formatted arguments first (research, analyst, support, copilot).
