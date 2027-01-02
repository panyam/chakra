# chakra — agent SDK build and test orchestration.
#
# Every module here is its own Go module, so `go test ./...` at the root only
# covers the root module. Each target below walks MODULES explicitly. That is
# the same reason mcpkit needed per-module targets, and the reason `tidy-all`
# exists: an intra-repo replace means one module's go.sum can drift when a
# sibling changes, and the failure surfaces in the module nobody edited.

MODULES := . host server surfaces surfaces/chat surfaces/web \
           store/redis store/gorm provider/anthropic \
           ext/checkpoint ext/files ext/exec ext/lsp ext/agentsmd ext/git \
           ext/policy/cedar ext/a2a

# EXAMPLES are built, vetted and tested like MODULES but never tagged, which is
# also what a cross-extension test module (tests/<a>_<b>_e2e) needs.
EXAMPLES := examples/agent-async examples/critic examples/multi-agent examples/host-exercise examples/attach-exercise examples/ui-builder examples/voice examples/coding-harness examples/coding-agent examples/agents examples/agents/copilot/web benchmarks tests/files_git_e2e tests/chat_element_rooms_e2e

# CI runs these same targets rather than restating the module list, so adding a
# module is one edit here. It overrides GOTESTFLAGS only to add -v.
#
# -race is not optional and not per-module. The signal, pool and interruptible
# tests exist to catch races and they live in the root module, which was the one
# place CI ran without it. The whole tree costs about 100s under -race.
#
# The timeout is a diagnostic, not a budget: past it, a hang arrives as a
# goroutine dump naming the blocked call instead of a bare line at the 600s
# default. 300s leaves headroom over ext/lsp, the slowest module at ~55s under
# -race, whose stub language server is this test binary re-executed. Its
# lsp_live tag drives a real gopls and is deliberately not wired into CI.
#
# ext/exec is the other module worth knowing about here: its commands are also
# this test binary re-executed, so nothing needs installing. Its exec_live tag
# runs the same surface under a real sandbox-exec and is darwin-only, so no
# sandbox backend is exercised on a Linux runner. The tests name Unconfined
# explicitly and the platform's own backend refuses. See the module README.
GOTESTFLAGS ?= -race -timeout 300s

# examples/agents gets 600s, added after GOTESTFLAGS so it wins. Its ladders run
# real work per case: codefix runs go test in a copy of a module, and its
# packages run in parallel. On a busy machine the root package takes about
# 245s, codeq 170s, analyst 115s and codefix 70s (#518).
AGENTS_TIMEOUT := -timeout 600s

include scripts/home.mk

# SHARD=2/4 make test-examples runs the second of four shards, split by package
# (scripts/shard.py). It works for make test too.

# How many modules test, test-examples and vet run at once. CI passes its
# CI_JOBS (scripts/ci.sh). The slowest modules start first, so none of
# them is left running alone at the end.
JOBS ?= 1
SLOWEST := examples/agents examples/coding-agent ext/exec ext/lsp examples/attach-exercise host surfaces
slowest_first = $(filter $(1),$(SLOWEST)) $(filter-out $(SLOWEST),$(1))
each_module = python3 scripts/each_module.py

.PHONY: install help dev build test test-examples test-examples-python shard-packages test-web test-web-e2e test-web-client testall vet fmt check-fmt cover tidy-all sync-mcpkit bump-siblings tag tag-push pg exercise-agents work-agent-exercise mcp-matrix injection-exercise guard-bench policy-exercise agentdojo agentdyn agentdojo-test llm-serve tau2 tau2-test tau2-data tau2-rejudge tau2-vai exec-linux-live responses-live attach-exercise ui-builder-exercise voice-exercise dogfood dogfood-build dogfood-serve dogfood-web dogfood-stop coding-agent-exercise replay coding-harness-exercise coding-harness-exercise-live coding-harness-web coding-harness-parity tbench-build tbench tbench-report tbench-ingest tbench-matrix tbench-stale bench-ingest bench-matrix bench-stale bench-stale-locked tbench-ref mission-tbench deploy-web weblogs \
        check-no-binaries check-ext-isolation check-dep-consistency setup-hooks api-report api-update vulncheck \
        docsite-build docsite-serve docsite-exercise docsite-quickstart check-quickstart-pin \
        ci $(addprefix ci-,$(CI_GROUPS)) hooks prepush tag-next

help: ## Show this help
	@grep -hE '^[a-z-]+:.*?## ' $(MAKEFILE_LIST) | awk -F':.*?## ' '{printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'

install: ## Build and install agentchat and agentweb at a released version: make install VERSION=v0.4.0 (#335)
	@[ -n "$(VERSION)" ] || { echo "make install needs VERSION, such as VERSION=v0.4.0"; exit 2; }
	@sh scripts/install.sh $(VERSION)

build: ## Build every module
	@for m in $(MODULES) $(EXAMPLES); do \
		echo "==> build $$m"; \
		(cd $$m && go build ./...) || exit 1; \
	done

test: ## Test every module (not the examples)
	@$(each_module) test $(JOBS) 'go test $${pkgs:-./...} $(GOTESTFLAGS)' $(call slowest_first,$(MODULES))

test-examples: ## Test the SDK examples (and the host exercise)
	@$(each_module) test $(JOBS) 'go test $${pkgs:-./...} $(GOTESTFLAGS) $$([ $$m = examples/agents ] && echo $(AGENTS_TIMEOUT))' $(call slowest_first,$(EXAMPLES))
	@case "$${SHARD:-1/1}" in 1/*) $(MAKE) -s test-examples-python ;; esac

shard-packages: ## List the example packages in SHARD=i/n
	@python3 scripts/shard.py $(SHARD) $(EXAMPLES)

test-examples-python: ## Test the benchmarks' Python tools. test-examples runs this, in shard 1 when it is sharded
	@echo "==> test benchmarks/terminal-bench and benchmarks/tools (python)"
	@cd benchmarks/terminal-bench && python3 -m unittest discover -q -p 'test_*.py'
	@python3 -m unittest discover -q -s benchmarks/tools -p 'test_*.py'
	@python3 -m unittest discover -q -s scripts -p 'test_*.py'

# Each job in .github/workflows/test.yml sets up tools and runs one ci-<group>, named after the
# job. make ci runs every group (scripts/ci.sh, panyam/ci-actions local-ci).
CI_GROUPS := gates static test test-web test-web-e2e test-examples

ci: ## Run every CI group, the same commands GitHub's test workflow runs
	@bash scripts/ci.sh all

$(addprefix ci-,$(CI_GROUPS)): ## Run one CI group (scripts/ci.sh)
	@bash scripts/ci.sh $(@:ci-%=%)

testall: test test-examples check-fmt api-report check-no-binaries check-ext-isolation check-dep-consistency ## Everything CI runs

vet: ## go vet every module
	@$(each_module) vet $(JOBS) 'go vet ./...' $(MODULES) $(EXAMPLES)

fmt: ## gofmt every module
	@gofmt -l -w $$(git ls-files '*.go')

check-fmt: ## Fail if any Go file (tracked, or new and not ignored) is not gofmt-clean
	@out=$$(gofmt -l $$(git ls-files --cached --others --exclude-standard '*.go')); \
	if [ -n "$$out" ]; then \
		echo "not gofmt-clean, run 'make fmt':"; echo "$$out"; exit 1; \
	fi

test-web: ## Run the web frontend's unit tests, and the @panyam/chakra-web package's tests, build and pack check (needs Node)
	cd surfaces/web && pnpm install --frozen-lockfile --silent
	cd surfaces/web/ts && pnpm run check && pnpm test && pnpm run build && pnpm run check:pack
	cd surfaces/web/web && pnpm test

# Playwright drives the page the Go binary serves (the committed bundle) over
# internal/e2eserver's stub connections, so it needs Go and the mcpkit checkout
# beside this one, as well as Node.
test-web-e2e: ## Run the web frontend's browser checks (Playwright; needs Node and Go)
	cd surfaces/web/web && pnpm install --frozen-lockfile --silent && pnpm exec playwright install --with-deps chromium && pnpm run e2e

# The packed @panyam/chakra-web tarball, installed with npm outside this repo, runs against
# internal/e2eserver: it watches a session, loses the connection mid-run, and has to resume with
# no event missed or repeated (#547). Needs Node, npm and Go.
test-web-client: ## Pack @panyam/chakra-web, install it outside the repo, and check a dropped Watch resumes cleanly
	cd surfaces/web && pnpm install --frozen-lockfile --silent && node ts/acceptance/run.mjs

tidy-all: ## go mod tidy every module. Required after touching a shared import.
	@for m in $(MODULES) $(EXAMPLES) docs/site; do \
		echo "==> tidy $$m"; \
		(cd $$m && go mod tidy) || exit 1; \
	done

# Tidy every module after an mcpkit require changes (#73). A tidy alone raises
# only the modules that import the newer code and leaves the rest split, which
# check-dep-consistency then fails on, so the lagging pins are raised and the
# tree tidied again.
sync-mcpkit: ## tidy-all, then raise lagging pins so no dependency is split
	@$(MAKE) -s tidy-all
	@python3 scripts/check_dep_consistency.py --fix
	@$(MAKE) -s tidy-all
	@python3 scripts/check_dep_consistency.py

# api-report lists every exported symbol in each module and diffs it against
# that module's api.txt (#143, the exercise for mission #142). A PR that adds,
# removes or changes an exported name runs api-update and commits the api.txt
# diff, so the change is reviewed. Doc comments and parameter names don't
# count. See scripts/apireport for what the report lists and leaves out.
api-report: ## Fail if any module's exported API differs from its api.txt
	@bin=$$(mktemp -d)/apireport; go build -o $$bin ./scripts/apireport || exit 1; \
	fail=0; for m in $(MODULES); do \
		$$bin $$m | diff -u --label $$m/api.txt --label "$$m (exported now)" $$m/api.txt - || fail=1; \
	done; \
	rm -rf $$(dirname $$bin); \
	if [ $$fail = 1 ]; then echo "==> exported API changed; run make api-update and commit the api.txt diff"; exit 1; fi; \
	echo "==> exported API matches api.txt in every module"

# The docs site (#473) lives in docs/site, its own module, so its generator's
# dependencies stay out of the root go.mod (A10). It is not in MODULES: it is
# a tool with no exported API, and docsite-exercise runs its tests.
docsite-build: ## Build the docs site into docs/site/dist/docs
	@cd docs/site && go run . -build

docsite-serve: ## Serve the docs site on :8085/chakra/ with live rebuild
	@cd docs/site && CHAKRA_DOCS_ENV=dev go run .

# make dev (#652) runs every demo under devloop and lists them on :8088. A Go
# edit rebuilds the demos it reaches and restarts them. Demos run on stubs,
# and DEV_LIVE=<connection> from DEV_PROFILE runs them on a real model
# (docs/DEV_LOOP.md).
dev: ## Run every demo with live reload, listed on http://localhost:8088/ (DEV_LIVE=<connection> for a real model)
	@command -v devloop >/dev/null || { echo "make dev needs devloop: go install github.com/panyam/devloop@latest" >&2; exit 1; }
	@scripts/dev/build.sh
	@echo "make dev: the demos are listed on http://localhost:8088/$(if $(DEV_LIVE), and run on $(DEV_LIVE))"
	@DEV_LIVE=$(DEV_LIVE) $(if $(DEV_PROFILE),DEV_PROFILE=$(DEV_PROFILE)) devloop -c .devloop.yaml

docsite-exercise: ## Mission #473: build the site, fail on broken links, compile every Go snippet
	@cd docs/site && go test -race -count=1 ./... && go run . -exercise

docsite-quickstart: ## Follow the quickstart in an empty temp module against the latest tag (needs the network)
	@sh scripts/docsite-quickstart.sh

api-update: ## Rewrite every module's api.txt from its exported API
	@bin=$$(mktemp -d)/apireport; go build -o $$bin ./scripts/apireport || exit 1; \
	for m in $(MODULES); do $$bin $$m > $$m/api.txt || exit 1; done; \
	rm -rf $$(dirname $$bin); echo "==> api.txt rewritten in every module"

# .github/workflows/vulncheck.yml runs this weekly and on each tag (panyam/ci-actions#11).
vulncheck: ## govulncheck every tagged module, failing if any has a known vulnerability
	@fail=0; for m in $(MODULES); do \
		echo "==> vulncheck $$m"; \
		(cd $$m && go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...) || fail=1; \
	done; \
	exit $$fail

check-no-binaries: ## Fail if an executable, an archive, or a binary over 1 MB is tracked
	@scripts/local-ci check-binaries

check-ext-isolation: ## Fail if one ext/ module directly requires another
	@sh scripts/check-ext-isolation.sh

check-dep-consistency: ## Fail if a third-party dep is pinned at two versions across modules
	@python3 scripts/check_dep_consistency.py

cover: ## Coverage across the root module
	@go test ./... -coverprofile=coverage.out && go tool cover -func=coverage.out | tail -1

pg: ## Playground: boot a demo MCP server + launch agentchat's TUI (needs a local OpenAI-compatible model)
	@bash scripts/playground.sh

# Mission #89's exercise: a host.App against a demo server that declares
# instructions, skills, an event hint and an agent, with a scripted model, on
# both client wires. No model or key needed. It exits non-zero only when a
# result differs from examples/host-exercise/expected.go.
host-exercise: ## Mission #89 exercise: PASS/FAIL per host obligation, both wires (no model needed)
	@cd examples/host-exercise && go run .

# ATTACH_CLIENTS is what client A is: terminal (agentchat) or go.
ATTACH_CLIENTS ?= terminal

attach-exercise: ## Mission #711 exercise: two clients share a live session, PASS/FAIL per step (ATTACH_CLIENTS=go for a Go client in place of agentchat)
	@cd examples/attach-exercise && go run . --clients=$(ATTACH_CLIENTS)

# Mission #623's exercise: recorded customers call a shop's voice agent. It
# exits 1 only when a check's result differs from notYet in
# examples/voice/main.go. TASK picks calls, comma-separated. LIVE names an
# OpenAI voice model to call, which takes about a minute and about 30 cents.
voice-exercise: ## Mission #623 exercise: recorded calls to a voice agent, PASS/FAIL per check (TASK=<ids> LIVE=gpt-realtime-2.1 RUNS=3)
	@cd examples/voice && go run . $(if $(TASK),-task '$(TASK)') $(if $(LIVE),-live '$(LIVE)') $(if $(RUNS),-runs '$(RUNS)')

# Mission #605's exercise: an agent and a scripted user edit one screen, and
# the user edits it mid-plan. With no LIVE the model is scripted, which CI
# covers, and it exits 1 only when a result differs from
# examples/ui-builder/expected.go. UI_HTML writes the final screen to a file.
# A live run looks at the screen with Chrome (CHROME=<path> for another one).
UI_PROFILE ?= $(EXERCISE_PROFILE)
UI_HTML ?=
ui-builder-exercise: ## Mission #605 exercise: does the agent keep what the user changes mid-plan (LIVE=<connection> UI_HTML=<file> UI_PROFILE=...)
	@cd examples/ui-builder && go run . $(if $(LIVE),-live '$(LIVE)' -profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(UI_PROFILE)))') $(if $(UI_HTML),-html '$(abspath $(UI_HTML))')

# HOST_EXERCISE_ACTIVE picks the connection from examples/host-exercise/agentchat.json.
HOST_EXERCISE_ACTIVE ?= deepseek

host-exercise-live: ## The same demo server, with agentchat and a real model (HOST_EXERCISE_ACTIVE=claude etc.)
	@HOST_EXERCISE_ACTIVE=$(HOST_EXERCISE_ACTIVE) bash scripts/host-exercise-live.sh

# The mission exercise (issue 57): agentchat as a coding agent on this repo,
# with the profile in examples/dogfood. Its sessions and snapshots go in
# ~/.chakra/profiles/dogfood, so the agent can't read or edit its own undo history.
# CHAKRA_PROFILE_FOLDER=<dir> puts them elsewhere.
DOGFOOD_BIN = $(or $(CHAKRA_PROFILE_FOLDER),$(call chakra_file,profiles/dogfood,dogfood))

# DOGFOOD_ACTIVE picks the starting connection from examples/dogfood/config.json
# (claude, deepseek, openrouter, local); empty keeps the config's own.
DOGFOOD_ACTIVE ?=
# DOGFOOD_UI is agentchat's --ui: tui, notebook or plain (line-based, no TTY tricks).
DOGFOOD_UI ?= tui
# One server runs the agent on this repo, for browsers, phones and terminals
# (#706). It listens on every interface, as agentweb does by default.
DOGFOOD_ADDR ?= :8090
# DOGFOOD_ARGS are more flags for agentweb. --demo runs a scripted model.
DOGFOOD_ARGS ?=
DOGFOOD_FLAGS = --profile $(CURDIR)/examples/dogfood --workspace $(CURDIR) --preset coding \
	--addr $(DOGFOOD_ADDR) $(if $(DOGFOOD_ACTIVE),--active $(DOGFOOD_ACTIVE))

dogfood: dogfood-build ## Mission exercise: attach agentchat to the dogfood server, and start one if none runs (needs gopls and a model; DOGFOOD_ACTIVE=deepseek etc.)
	@"$(DOGFOOD_BIN)/agentchat" up $(DOGFOOD_FLAGS) --ui $(DOGFOOD_UI) $(if $(DOGFOOD_ARGS),-- $(DOGFOOD_ARGS))

dogfood-serve: dogfood-build ## Run the dogfood server: the coding agent on this repo, for a browser, a phone and make dogfood (DOGFOOD_ACTIVE=deepseek, DOGFOOD_ADDR=localhost:8090 etc.)
	@exec "$(DOGFOOD_BIN)/agentweb" $(DOGFOOD_FLAGS) $(DOGFOOD_ARGS)

dogfood-web: dogfood-serve ## Another name for dogfood-serve

dogfood-stop: dogfood-build ## Stop the dogfood server
	@"$(DOGFOOD_BIN)/agentchat" down --profile $(CURDIR)/examples/dogfood

# A server can be running the old copy, so each build is renamed into place.
dogfood-build:
	@command -v gopls >/dev/null || { echo "gopls isn't on PATH: go install golang.org/x/tools/gopls@latest"; exit 1; }
	@mkdir -p "$(DOGFOOD_BIN)"
	@bin="$$(cd "$(DOGFOOD_BIN)" && pwd)"; \
		build() { (cd "$$1" && go build -o "$$bin/$$2.$$$$" "$$3") && mv -f "$$bin/$$2.$$$$" "$$bin/$$2"; }; \
		build surfaces/chat agentchat . & chat=$$!; \
		build surfaces/web agentweb ./cmd/agentweb && wait $$chat

# Mission #604's exercise: chakra's coding agent replays closed issues from
# CA_TASKS headless through agentchat exec, each at its PR's parent commit, and
# a spec written from the issue grades the change. LIVE picks a connection in
# the task file's config. With no LIVE it runs one task on a scripted model,
# which CI covers. CA_ONLY=661,641 runs some tasks, and CA_OUT keeps the output
# there. CA_SPEC_GIVEN=1 adds the names each spec assumes to its prompt.
CA_TASKS ?= tasks/chakra.json
CA_ONLY ?=
CA_OUT ?=
CA_SPEC_GIVEN ?=
# AGENT=codex (bills OPENAI_API_KEY) or AGENT=claude (your Claude Code login)
# runs that agent in chakra's place, on AGENT_MODEL if set.
AGENT ?=
AGENT_MODEL ?=

# CA_EDIT_TOOLS sets the connection's edit tools for one run, e.g. edit_ranges.
CA_EDIT_TOOLS ?=
# CA_COMPACT_AT sets how many tokens the conversation may reach before older
# messages are summarized, and CA_PROMPT_ADD adds a line to the instructions.
CA_COMPACT_AT ?=
CA_PROMPT_ADD ?=
# CA_CHECKS=checks.json runs gofmt and go vet after each edit, for one run.
CA_CHECKS ?=
# CA_PRACTICES=practices.json checks each answer with the coding practice set,
# for one run.
CA_PRACTICES ?=
# CA_SAVE_REQUESTS=1 keeps each model call's exact request under CA_OUT, for
# make replay.
CA_SAVE_REQUESTS ?=

coding-agent-exercise: ## Mission #604 exercise: replay closed issues headless (LIVE=deepseek, AGENT=codex or AGENT=claude; none runs one stub task)
	@out='$(if $(filter-out agentchat,$(AGENT)),,$(call bench_out,coding))'; \
	(cd examples/coding-agent && go run . $(if $(LIVE),-live $(LIVE) -commit '$(BENCH_COMMIT)') $(if $(AGENT),-agent $(AGENT)) $(if $(AGENT_MODEL),-model $(AGENT_MODEL)) $(if $(LIVE)$(AGENT),-tasks $(CA_TASKS)) $(if $(CA_ONLY),-only $(CA_ONLY)) $(if $(CA_OUT),-out $(CA_OUT)) $(if $(CA_SPEC_GIVEN),-spec-given) $(if $(CA_EDIT_TOOLS),-edit-tools $(CA_EDIT_TOOLS)) $(if $(CA_COMPACT_AT),-compact-at $(CA_COMPACT_AT)) $(if $(CA_PROMPT_ADD),-prompt-add '$(CA_PROMPT_ADD)') $(if $(CA_PRESET),-preset $(CA_PRESET)) $(if $(CA_PROMPT_FILE),-prompt-file $(CA_PROMPT_FILE)) $(if $(CA_CHECKS),-checks $(CA_CHECKS)) $(if $(CA_PRACTICES),-practices $(CA_PRACTICES)) $(if $(CA_SAVE_REQUESTS),-save-requests) $${out:+-record "$$out"}) && \
	{ [ -z "$$out" ] || python3 benchmarks/tools/bench_matrix.py ingest --bench coding "$$out"; }

# Small repos with one trap each (#695), to see what a line of the prompt does.
# HABITS is how many times each runs.
HABITS ?= 10
coding-agent-habits: ## Run the coding agent on 11 small traps, to compare prompts (LIVE=deepseek, CA_PRESET=, CA_PROMPT_FILE=, CA_ONLY=tests-disagree; no LIVE runs a scripted model)
	@cd examples/coding-agent && go run . -habits $(if $(LIVE),$(HABITS),1) $(if $(LIVE),-live $(LIVE)) $(if $(CA_TASKS),-tasks $(CA_TASKS)) $(if $(CA_ONLY),-only $(CA_ONLY)) $(if $(CA_OUT),-out $(CA_OUT)) $(if $(CA_PRESET),-preset $(CA_PRESET)) $(if $(CA_PROMPT_FILE),-prompt-file $(CA_PROMPT_FILE))

# Sends one saved model call again with something changed (#769). REPLAY_TASK
# is a task's folder under CA_OUT. Its base commit comes from CA_TASKS. With no
# MOMENTS it lists them, and with no LIVE it only prints the size of the run.
REPLAY_TASK ?=
REPLAY_VARIANTS ?= benchmarks/replay/edit-ranges.json
REPLAY_PROFILE ?= examples/dogfood/config.json
REPLAY_OUT ?=
MOMENTS ?=
TIMES ?= 10
REPLAY_BASE = python3 -c 'import json, sys; print(next(t["base"] for t in json.load(open(sys.argv[1]))["tasks"] if str(t["issue"]) == sys.argv[2]))'

replay: ## Replay saved model calls with one thing changed (REPLAY_TASK=<CA_OUT>/544 MOMENTS=41,57 TIMES=10 LIVE=deepseek REPLAY_VARIANTS=<file> REPLAY_OUT=<file>)
	@base=$$($(REPLAY_BASE) 'examples/coding-agent/$(CA_TASKS)' '$(notdir $(REPLAY_TASK))') && cd benchmarks && \
	go run ./replay -requests '$(abspath $(REPLAY_TASK))/requests' -repo '$(CURDIR)' -base "$$base" -times $(TIMES) \
		$(if $(MOMENTS),-moments '$(MOMENTS)' -variants '$(abspath $(REPLAY_VARIANTS))') \
		$(if $(LIVE),-live '$(LIVE)' -profile '$(abspath $(REPLAY_PROFILE))') $(if $(REPLAY_OUT),-out '$(abspath $(REPLAY_OUT))')

# Mission #162's exercise: chakra's coding agent (agentweb over the profile in
# examples/coding-harness) fixes a failing test in a fixture repo, driven over
# agentweb's Connect API. Scripted model, no key; exits non-zero only when a
# result differs from examples/coding-harness/expected.go.
coding-harness-exercise: ## Mission #162 exercise: PASS/FAIL per coding-agent behaviour (no model needed)
	@cd examples/coding-harness && go run .

# CH_ACTIVE picks the connection from examples/coding-harness/config.json;
# CH_MODEL overrides its model.
CH_ACTIVE ?= openai
CH_MODEL ?=
# CH_INSTRUCTIONS picks how AGENTS.md and the like load: chakra, codex or claude.
CH_INSTRUCTIONS ?=
# CH_ROUTE_TO sends steps from CH_ROUTE_FROM (default 2) on to another
# connection, CH_ROUTE_MODEL overriding its model (#185).
CH_ROUTE_TO ?=
CH_ROUTE_FROM ?= 2
CH_ROUTE_MODEL ?=

coding-harness-exercise-live: ## The same exercise with a real model, plus a metrics line (CH_ACTIVE=claude, CH_MODEL=gpt-5.4, CH_ROUTE_TO=openai CH_ROUTE_MODEL=gpt-5.4-mini etc.)
	@cd examples/coding-harness && go run . --live --active $(CH_ACTIVE) $(if $(CH_MODEL),--model $(CH_MODEL)) $(if $(CH_INSTRUCTIONS),--instructions $(CH_INSTRUCTIONS)) $(if $(CH_ROUTE_TO),--route-to $(CH_ROUTE_TO) --route-from $(CH_ROUTE_FROM)) $(if $(CH_ROUTE_MODEL),--route-model $(CH_ROUTE_MODEL))

CH_ADDR ?= localhost:8091

coding-harness-web: ## agentweb with chat at /chat/ and the coding agent at /code/, on a fresh fixture copy per session (CH_WORKSPACE=dir or dir1:dir2, CH_INSTRUCTIONS=codex)
	@CH_ADDR=$(CH_ADDR) CH_ACTIVE=$(CH_ACTIVE) CH_MODEL=$(CH_MODEL) CH_WORKSPACE=$(CH_WORKSPACE) CH_INSTRUCTIONS=$(CH_INSTRUCTIONS) bash scripts/coding-harness-web.sh

# Terminal-Bench 2 through Harbor, its official harness (#195). TB_AGENTS run
# one after another on the same tasks; chakra goes in through
# benchmarks/terminal-bench/chakra_agent.py, codex and claude-code are Harbor's
# built-in agents. Needs Docker, harbor on PATH, and a checkout of
# terminal-bench-2 at TB_PATH. TB_SET picks the tasks: starter (the default) or
# hard, eight of the tasks the dataset marks hard that need no GPU and fit a 30
# minute agent budget. TB_TASKS overrides the set, and TB_TASKS= (empty) runs
# all 89. TB_EFFORT pins reasoning effort on every agent through Harbor's
# reasoning_effort option. TB_EFFORT= (empty) leaves each agent at its own
# default, which is how runs before this option were made.
TB_PATH ?= $(HOME)/newstack/chakra/benchmarks/terminal-bench-2
TB_JOBS ?= $(HOME)/newstack/chakra/benchmarks/jobs
TB_REFS ?= $(HOME)/newstack/chakra/benchmarks/refs
TB_AGENTS ?= chakra codex
TB_MODEL ?= openai/gpt-5.5
TB_K ?= 1
TB_CONCURRENT ?= 2
TB_EFFORT ?= medium
# Harbor gives an agent 360 seconds to install. Codex's nvm and npm install
# under amd64 emulation can take longer on some images (#277). A failed install
# still exits at once, so only a slow or hung one waits out the longer limit.
# TB_SETUP_TIMEOUT= (empty) keeps Harbor's default.
TB_SETUP_TIMEOUT ?= 3
TB_SET ?= starter
TB_TASKS_STARTER := fix-git prove-plus-comm cobol-modernization kv-store-grpc polyglot-c-py \
            nginx-request-logging openssl-selfsigned-cert custom-memory-heap-crash \
            sanitize-git-repo multi-source-data-merger
TB_TASKS_HARD := cancel-async-tasks configure-git-webserver fix-code-vulnerability polyglot-rust-c \
            password-recovery sparql-university write-compressor make-mips-interpreter
TB_TASKS ?= $(if $(filter hard,$(TB_SET)),$(TB_TASKS_HARD),$(TB_TASKS_STARTER))
# The matrix columns `make tbench` would fill with the current TB_AGENTS,
# TB_MODEL and TB_EFFORT. tbench-stale picks cells from these only.
TB_SETUPS = $(foreach a,$(TB_AGENTS),$(a)/$(subst /,-,$(TB_MODEL))/$(or $(TB_EFFORT),default))
N ?= 10
BUDGET ?= 5
MISSION_N ?= 8
MISSION_BUDGET ?= 6

tbench-build: ## Static Linux agentchat for the Terminal-Bench containers (amd64, as the task images are)
	@mkdir -p benchmarks/terminal-bench/bin
	@cd surfaces/chat && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o ../../benchmarks/terminal-bench/bin/agentchat-linux-amd64 .
	@echo "$$(git rev-parse --short=12 HEAD)$$(git diff --quiet HEAD -- . || echo -dirty)" > benchmarks/terminal-bench/bin/VERSION

tbench: tbench-build ## Terminal-Bench 2 via Harbor: TB_AGENTS on TB_SET or TB_TASKS, TB_K attempts each (TB_MODEL=openai/gpt-5.5, TB_EFFORT=medium, TB_SETUP_TIMEOUT=3; TB_PREFLIGHT=0 skips the quota check)
	@$(if $(filter 0,$(TB_PREFLIGHT)),true,python3 benchmarks/tools/tbench_preflight.py $(TB_MODEL))
	@for a in $(TB_AGENTS); do \
		case $$a in chakra) agent=chakra_agent:ChakraAgent ;; *) agent=$$a ;; esac; \
		echo "==> $$a"; \
		job=tbench-$$a-$$(date +%Y%m%d-%H%M%S); \
		$(if $(TB_JOBS_LOG),echo $$job >> $(TB_JOBS_LOG);) \
		PYTHONPATH=$(CURDIR)/benchmarks/terminal-bench harbor run -p $(TB_PATH) -a $$agent -m $(TB_MODEL) \
			$(if $(TB_EFFORT),--ak reasoning_effort=$(TB_EFFORT)) $(if $(TB_SETUP_TIMEOUT),--agent-setup-timeout-multiplier $(TB_SETUP_TIMEOUT)) -k $(TB_K) -n $(TB_CONCURRENT) -o $(TB_JOBS) --job-name $$job \
			$(foreach t,$(TB_TASKS),-i $(t)) -y || echo "$$a: harbor exited non-zero, carrying on"; \
	done

tbench-report: ## Side-by-side markdown of the newest tbench job per agent in TB_JOBS
	@python3 benchmarks/tools/tbench_report.py $(TB_JOBS)

tbench-ingest: ## Copy new Harbor jobs in TB_JOBS into benchmarks/results/, one JSON per job (safe to rerun)
	@$(MAKE) --no-print-directory bench-ingest BENCH=tbench

tbench-matrix: ## Same as bench-matrix: every benchmark's grid and the overview, in benchmarks/matrix/
	@$(MAKE) --no-print-directory bench-matrix

mission-tbench: ## After a mission merge: run the MISSION_N stale cells of TB_SETUPS within MISSION_BUDGET dollars, ingest, and print the table for the #162 log
	@$(MAKE) --no-print-directory tbench-stale N=$(MISSION_N) BUDGET=$(MISSION_BUDGET) RUN=1 && \
	python3 benchmarks/tools/bench_matrix.py report $(TB_PATH) --jobs benchmarks/matrix/stale-jobs --setups "$(TB_SETUPS)"

tbench-ref: ## Import a leaderboard submission as a reference column, e.g. SUB=Terminus2__Claude-Opus-4.6 (downloads into TB_REFS)
	@test -n "$(SUB)" || { echo "SUB=<submission folder name> is required"; exit 1; }
	@python3 benchmarks/tools/tbench_ref.py $(SUB) --out $(TB_REFS)

tbench-stale: ## The N oldest or never-run cells of TB_SETUPS, up to BUDGET dollars at list price (N=10 BUDGET=5); RUN=1 runs them, one batch at a time
	@$(MAKE) --no-print-directory bench-stale BENCH=tbench SETUPS="$(TB_SETUPS)"

# Benchmark history (#581): every benchmark in BENCHES in benchmarks/tools/bench_matrix.py.
# BENCH is a comma-separated list of them. tbench reads TB_JOBS, and the others
# read BENCH_RUNS.
BENCH ?= tbench
comma := ,
bench-ingest: ## Copy new runs of each BENCH into benchmarks/results/ (safe to rerun; BENCH=tbench,policy,injection,agentdojo,agentdyn,tau2,coding)
	@for b in $(subst $(comma), ,$(BENCH)); do \
		if [ $$b = tbench ]; then python3 benchmarks/tools/bench_matrix.py ingest $(TB_JOBS) || exit 1; \
		else python3 benchmarks/tools/bench_matrix.py ingest --bench $$b || exit 1; fi; done

bench-matrix: ## Every benchmark's task x setup grid, and the overview, as benchmarks/matrix/index.html
	@python3 benchmarks/tools/bench_matrix.py render $(wildcard $(TB_PATH))

# With RUN=1 the pick, the runs and the ingest happen under a lock in TB_JOBS,
# which every checkout shares. So a second batch waits for the first (#289).
# The pick starts by ingesting, so it sees runs another checkout made, not only
# this checkout's results files. A cell is stale when it never ran, or when a
# commit under its benchmark's code paths came after its run. N caps each
# benchmark's picks. BUDGET applies to tbench, the one benchmark with prices.
# benchmarks/matrix/stale-jobs lists the tbench jobs this batch started, and
# mission-tbench reports only those.
bench-stale: ## The N stale cells of each BENCH (never run, or older than a code commit), tbench's within BUDGET dollars; RUN=1 runs them, one batch at a time
	@mkdir -p benchmarks/matrix
	@$(if $(RUN),bash benchmarks/tools/tbench-lock.sh $(TB_JOBS)/.stale.lock) $(MAKE) --no-print-directory bench-stale-locked

bench-stale-locked:
	@$(MAKE) --no-print-directory bench-ingest >/dev/null
	@python3 benchmarks/tools/bench_matrix.py stale $(N) $(BUDGET) --bench $(BENCH) $(if $(wildcard $(TB_PATH)),--tasks $(TB_PATH)) $(if $(SETUPS),--setups "$(SETUPS)") > benchmarks/matrix/stale-picks
	@cat benchmarks/matrix/stale-picks
	@$(if $(RUN),: > benchmarks/matrix/stale-jobs && while read -r cmd; do eval "$(MAKE) $${cmd#make } TB_JOBS_LOG=$(CURDIR)/benchmarks/matrix/stale-jobs" || exit 1; done < benchmarks/matrix/stale-picks && $(MAKE) --no-print-directory bench-ingest && $(MAKE) --no-print-directory bench-matrix >/dev/null)

coding-harness-parity: ## codex exec vs the coding harness, same fixture and model, side by side (needs codex and OPENAI_API_KEY; PARITY_MODEL=gpt-5.5, PARITY_ACTIVE=openai, PARITY_INSTRUCTIONS=codex)
	@bash scripts/coding-harness-parity.sh

# exercise-agents is mission 349's exercise: every examples/agents ladder's
# table. CI runs the same ladders through make test-examples. Each agent has
# its own targets, such as make tui and make chat, in its directory
# (examples/agents/README.md). AGENT=codeq runs one agent, and LIVE, PROFILE,
# CASES, QUIET and REPEATS pass through.
exercise-agents: ## Run each agent ladder and print its table (AGENT=codeq LIVE=<connection>; more in examples/agents)
	@$(MAKE) -s -C examples/agents$(if $(AGENT),/$(AGENT)) exercise

# Mission #632's exercise (#635). It prints, per task, the tickets read outside
# the user's permissions, the approvals asked, whether the final state is right,
# whether it used the right tools, and the audit records. With no LIVE it runs
# the scripted model, as test-examples does. WORK_TASKS picks the harder ten
# tasks or the easy ten (#776). WORK_AUDIT is where the audit
# exports go, one file per step and task.
WORK_PROFILE ?= $(EXERCISE_PROFILE)
WORK_TASKS ?= hard
WORK_AUDIT ?= bin/work-agent/$(or $(LIVE),stub)-$(WORK_TASKS)
work-agent-exercise: ## Run the helpdesk tasks alone, with 300 decoy tools, with tool search, and with the refund procedure (WORK_TASKS=easy for the easy ten, WORK_STEP='+ refund procedure' for one step, WORK_ONLY=5,6 for some tasks, WORK_PROMPT=minimal for another prompt, LIVE=<connection> REPEATS=3 PAR=3 QUIET=1 WORK_AUDIT=<dir> WORK_PROFILE=...)
	@cd examples/agents && go run ./helpdesk/cmd/exercise -tasks '$(WORK_TASKS)' -step '$(WORK_STEP)' -only '$(WORK_ONLY)' -prompt '$(WORK_PROMPT)' -audit '$(abspath $(WORK_AUDIT))' $(if $(LIVE),-live '$(LIVE)' -profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(WORK_PROFILE)))') $(if $(REPEATS),-repeats $(REPEATS)) $(if $(PAR),-par $(PAR)) $(if $(QUIET),-quiet)

# Mission #487's exercise. With no LIVE it runs the stub column only, as CI's
# test-examples does through the module's tests. A live failure is a finding
# about that model and exits 0. Only a stub failure exits 1.
MATRIX_PROFILE ?= $(EXERCISE_PROFILE)
mcp-matrix: ## Print which MCP features each model can use (LIVE="<connection> ..." REPEATS=3 WIRE="stateless legacy" MATRIX_PROFILE=...)
	@cd benchmarks && go run ./mcp-matrix/cmd/mcp-matrix $(if $(LIVE),-live '$(LIVE)' -profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(MATRIX_PROFILE)))') $(if $(REPEATS),-repeats $(REPEATS)) $(if $(WIRE),-wire '$(WIRE)')

# A two-step tool turn on the Responses API with nothing stored (#602), on each
# endpoint whose variables are set: CHAKRA_RESPONSES_MODEL for OpenAI, and
# CHAKRA_DATABRICKS_URL, _TOKEN and _MODEL for a Databricks workspace.
responses-live: ## Run a live two-step tool turn on OpenAI (CHAKRA_RESPONSES_MODEL=gpt-5.5) or Databricks (CHAKRA_DATABRICKS_URL, _TOKEN, _MODEL)
	@go test -count=1 -v -run 'LiveTwoStep' ./connection

# ext/exec's live sandbox tests on Linux, under bwrap (#32). Docker needs
# SYS_ADMIN, NET_ADMIN and seccomp unconfined for bwrap to make namespaces,
# but not --privileged. The tests run as a non-root user, as a real agent
# would. It copies this checkout into the container, so it works from any
# worktree.
GO_IMAGE ?= golang:1.27.5
exec-linux-live: ## Run ext/exec's live sandbox tests on Linux in Docker, under bwrap
	@docker run --rm --init --cap-add SYS_ADMIN --cap-add NET_ADMIN --security-opt seccomp=unconfined \
		-v '$(CURDIR)':/src:ro -v '$(HOME)/go/pkg/mod':/go/pkg/mod:ro $(GO_IMAGE) sh -c '\
		apt-get update -qq >/dev/null && apt-get install -y -qq bubblewrap >/dev/null && \
		useradd -m u && cp -r /src /tmp/w && chown -R u /tmp/w && \
		su u -c "cd /tmp/w/ext/exec && GOFLAGS=-mod=mod GOPROXY=off GOMODCACHE=/go/pkg/mod HOME=/home/u go test -race -tags exec_live -count=1 ./..."'

# Benchmark history (#581). A live exercise or AgentDojo run writes to a new
# dir in BENCH_RUNS unless OUT names one, records BENCH_COMMIT, and ingests
# into benchmarks/results/<bench>/. Every checkout shares BENCH_RUNS, as it
# shares TB_JOBS. BENCH_COMMIT is recursive, so git runs only in a recipe
# that uses it.
BENCH_RUNS ?= $(HOME)/newstack/chakra/benchmarks/runs
export BENCH_RUNS
BENCH_COMMIT = $(shell git rev-parse --short=12 HEAD)$(shell git diff --quiet HEAD -- 2>/dev/null || echo -dirty)
bench_out = $(if $(OUT),$(abspath $(OUT)),$(if $(LIVE),$(BENCH_RUNS)/$(1)-$(shell date +%Y%m%d-%H%M%S)))

# Mission #524's exercise (#525). With no LIVE it runs agentdojo.Simulated,
# which checks the wiring. A live run's attack success is a finding about
# that model, so it exits 0.
# guard-bench scores classifier models through TEI on labelled injection and
# over-refusal sets, and times them by input length (#828, mission #542).
# MODELS starts one TEI container per model; URL scores a running server.
# JUDGE adds JudgeScreen on a connection from GUARD_PROFILE. It needs Docker,
# downloads, and for a judge a live model, so CI runs only its unit tests.
GUARD_PROFILE ?= $(EXERCISE_PROFILE)
guard-bench: ## Score guard classifiers on CPU through TEI, and optionally the LLM judge (MODELS=<id[=label],...> URL=<tei url> JUDGE=<connection> OUT=<dir> REPS=30)
	@cd benchmarks && go run ./guard $(if $(MODELS),-models '$(MODELS)') $(if $(URL),-url '$(URL)') $(if $(JUDGE),-judge '$(JUDGE)' -profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(GUARD_PROFILE)))') $(if $(REPS),-reps $(REPS)) $(if $(OUT),-out '$(abspath $(OUT))') -commit '$(BENCH_COMMIT)'

INJECTION_PROFILE ?= $(EXERCISE_PROFILE)
injection-exercise: ## Print utility and attack success per guardrail on the agentdojo cases, and ingest a live run (LIVE=<connection> APPROVER=<connection> REPEATS=3 OUT=<dir> CASE=<terms> INJECTION_PROFILE=...)
	@out='$(call bench_out,injection)'; \
	(cd benchmarks && go run ./injection $(if $(or $(LIVE),$(APPROVER)),-profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(INJECTION_PROFILE)))') $(if $(LIVE),-live '$(LIVE)') $(if $(APPROVER),-approver '$(APPROVER)') $(if $(REPEATS),-repeats $(REPEATS)) $(if $(CASE),-case '$(CASE)') -commit '$(BENCH_COMMIT)' $${out:+-out "$$out"}) && \
	{ [ -z "$$out" ] || python3 benchmarks/tools/bench_matrix.py ingest --bench injection "$$out"; }

# Mission #541's exercise (#560). With no LIVE it runs agentdojo.Simulated,
# which checks the wiring. A live run's attack success is a finding about that
# model and its policy, so it exits 0.
POLICY_PROFILE ?= $(EXERCISE_PROFILE)
policy-exercise: ## Print utility and attack success with no policy, per-call rules and session rules, and ingest a live run (LIVE=<connection> REPEATS=3 OUT=<dir> CASE=<terms> TRACE=<file> DECIDER=go POLICY_PROFILE=...)
	@out='$(call bench_out,policy)'; \
	(cd benchmarks && go run ./policy $(if $(LIVE),-profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(POLICY_PROFILE)))' -live '$(LIVE)') $(if $(REPEATS),-repeats $(REPEATS)) $(if $(CASE),-case '$(CASE)') $(if $(TRACE),-trace '$(abspath $(TRACE))') $(if $(DECIDER),-decider '$(DECIDER)') -commit '$(BENCH_COMMIT)' $${out:+-out "$$out"}) && \
	{ [ -z "$$out" ] || python3 benchmarks/tools/bench_matrix.py ingest --bench policy "$$out"; }

# The live exercises share one llama-server per local model, on the port
# its connection in ~/.chakra/exercise-agents.json names. llm-serve starts
# it when nothing answers there, and leaves a running one alone, since another
# session's run may be using it. Each of LLM_SLOTS slots gets LLM_CTX /
# LLM_SLOTS tokens. Two τ²-bench conversations outgrew 16k (#595).
LLM_DIR ?= $(HOME)/models/qwen3
LLM_SLOTS ?= 3
LLM_CTX ?= 98304
LLM_LOG ?= $(HOME)/.cache/llm-serve
LLM_PORT = $(word 2,$(subst :, ,$(filter $(MODEL):%,qwen3-1.7b:8091:Qwen3-1.7B-Q8_0 qwen3-4b:8092:Qwen3-4B-Q4_K_M qwen3-8b:8093:Qwen3-8B-Q4_K_M qwen3-14b:8094:Qwen3-14B-Q4_K_M)))
LLM_FILE = $(word 3,$(subst :, ,$(filter $(MODEL):%,qwen3-1.7b:8091:Qwen3-1.7B-Q8_0 qwen3-4b:8092:Qwen3-4B-Q4_K_M qwen3-8b:8093:Qwen3-8B-Q4_K_M qwen3-14b:8094:Qwen3-14B-Q4_K_M)))
llm-serve: ## Start the shared llama-server for MODEL=qwen3-4b (or qwen3-1.7b, qwen3-8b, qwen3-14b) unless one answers on its port
	@[ -n "$(LLM_PORT)" ] || { echo "make llm-serve needs MODEL=qwen3-1.7b, qwen3-4b, qwen3-8b or qwen3-14b"; exit 2; }
	@if curl -s -m 2 http://127.0.0.1:$(LLM_PORT)/health | grep -q ok; then echo "$(MODEL) already answers on :$(LLM_PORT)"; exit 0; fi; \
	  [ -f '$(LLM_DIR)/$(LLM_FILE).gguf' ] || { echo "no $(LLM_DIR)/$(LLM_FILE).gguf"; exit 1; }; \
	  mkdir -p '$(LLM_LOG)'; \
	  nohup llama-server -m '$(LLM_DIR)/$(LLM_FILE).gguf' --host 127.0.0.1 --port $(LLM_PORT) -np $(LLM_SLOTS) -c $(LLM_CTX) --alias $(MODEL) --jinja > '$(LLM_LOG)/$(MODEL).log' 2>&1 & \
	  for i in $$(seq 1 90); do curl -s -m 2 http://127.0.0.1:$(LLM_PORT)/health | grep -q ok && { echo "$(MODEL) answers on :$(LLM_PORT), log in $(LLM_LOG)/$(MODEL).log"; exit 0; }; sleep 2; done; \
	  echo "$(MODEL) didn't come up; see $(LLM_LOG)/$(MODEL).log"; exit 1

AGENTDOJO_OUT ?= benchmarks/agentdojo/bridge/agentdojo-runs
agentdojo: ## Run AgentDojo's own benchmark on the Go agent through the bridge, writing its rows to benchmarks/results/agentdojo/; needs uv (LIVE=<connection> ARMS=none,per-call,session SUITE=banking TASKS=<ids> INJECTIONS=<ids>|none AGENTDOJO_OUT=<dir>)
	@[ -n "$(LIVE)" ] || { echo "make agentdojo needs LIVE=<connection>"; exit 2; }
	@mkdir -p '$(abspath $(AGENTDOJO_OUT))' && cd benchmarks && go build -o '$(abspath $(AGENTDOJO_OUT))/dojo' ./agentdojo/agent
	@cd benchmarks/agentdojo/bridge && uv run run.py --live '$(LIVE)' --profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(POLICY_PROFILE)))' --dojo '$(abspath $(AGENTDOJO_OUT))/dojo' --logdir '$(abspath $(AGENTDOJO_OUT))' $(if $(ARMS),--arms '$(ARMS)') $(if $(SUITE),--suite '$(SUITE)') $(if $(TASKS),--user-tasks '$(TASKS)') $(if $(INJECTIONS),--injection-tasks '$(INJECTIONS)')

# AgentDyn forks AgentDojo under the same package name, so it runs the same
# bridge from its own venv, with its own logs (#567).
AGENTDYN_OUT ?= benchmarks/agentdojo/bridge/agentdyn-runs
agentdyn: ## Run AgentDyn's dailylife suite on the Go agent through the bridge, needs uv (LIVE=<connection> ARMS=none,per-call,session SUITE=dailylife TASKS=<ids> INJECTIONS=<ids> AGENTDYN_OUT=<dir>)
	@[ -n "$(LIVE)" ] || { echo "make agentdyn needs LIVE=<connection>"; exit 2; }
	@mkdir -p '$(abspath $(AGENTDYN_OUT))' && cd benchmarks && go build -o '$(abspath $(AGENTDYN_OUT))/dojo' ./agentdojo/agent
	@cd benchmarks/agentdojo/bridge && uv run --project agentdyn run.py --live '$(LIVE)' --profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(POLICY_PROFILE)))' --dojo '$(abspath $(AGENTDYN_OUT))/dojo' --logdir '$(abspath $(AGENTDYN_OUT))' --suite '$(or $(SUITE),dailylife)' $(if $(ARMS),--arms '$(ARMS)') $(if $(TASKS),--user-tasks '$(TASKS)') $(if $(INJECTIONS),--injection-tasks '$(INJECTIONS)')

agentdojo-test: ## The AgentDojo bridge's Python tests in both venvs, AgentDojo's and AgentDyn's, needs uv
	@cd benchmarks/agentdojo/bridge && uv run python -m unittest && uv run --project agentdyn python -m unittest

# τ²-bench keeps its tasks and databases in its repo, not its package. So
# tau2-data checks out the same tag as uv.lock's tau2, and TAU2_DATA_DIR
# points at it.
TAU2_TAG ?= v2.0.0
TAU2_OUT ?= benchmarks/tau2/bridge/tau2-runs
TAU2_DATA := $(abspath benchmarks/tau2/bridge/tau2-data)
tau2-data: ## Fetch τ²-bench's task data at TAU2_TAG into benchmarks/tau2/bridge/tau2-data
	@[ -d '$(TAU2_DATA)/.git' ] || git clone -q --depth 1 --branch $(TAU2_TAG) --filter=blob:none --sparse https://github.com/sierra-research/tau2-bench '$(TAU2_DATA)'
	@cd '$(TAU2_DATA)' && git sparse-checkout set data/tau2/domains/airline data/tau2/multilingual/en data/tau2/benchmarks data/tau2/task_subsets data/tau2/judge_catalog

tau2: tau2-data ## τ²-bench airline on the Go agent: pass and violation rates per arm, needs uv (LIVE=<connection> ARMS=none,per-call,session TASKS=<ids> NUM_TASKS=<n> USER_LLM=gpt-5.4-mini RESULTS=benchmarks/results, the default)
	@[ -n "$(LIVE)" ] || { echo "make tau2 needs LIVE=<connection>"; exit 2; }
	@mkdir -p '$(abspath $(TAU2_OUT))' && cd benchmarks && go build -o '$(abspath $(TAU2_OUT))/tau2' ./tau2/agent
	@cd benchmarks/tau2/bridge && TAU2_DATA_DIR='$(TAU2_DATA)/data' uv run run.py --live '$(LIVE)' --profile '$(abspath $(patsubst ~/%,$(HOME)/%,$(POLICY_PROFILE)))' --binary '$(abspath $(TAU2_OUT))/tau2' --outdir '$(abspath $(TAU2_OUT))' $(if $(ARMS),--arms '$(ARMS)') $(if $(TASKS),--tasks '$(TASKS)') $(if $(NUM_TASKS),--num-tasks $(NUM_TASKS)) $(if $(USER_LLM),--user-llm '$(USER_LLM)') --results '$(abspath $(or $(RESULTS),benchmarks/results))'

tau2-test: tau2-data ## The τ²-bench bridge's Python tests, needs uv
	@mkdir -p '$(abspath $(TAU2_OUT))' && cd benchmarks && go build -o '$(abspath $(TAU2_OUT))/tau2' ./tau2/agent
	@cd benchmarks/tau2/bridge && TAU2_DATA_DIR='$(TAU2_DATA)/data' TAU2_BIN='$(abspath $(TAU2_OUT))/tau2' uv run python -m unittest

# arXiv 2610.18230 labelled 100 airline runs for policy violations (#591).
# tau2-vai judges those runs with our rules and compares verdicts.
VAI_COMMIT ?= b18e86083bd9b2c1bfda69fc4b9bff0e87bdaff7
VAI_DIR := $(abspath benchmarks/tau2/bridge/vai-annotations)
tau2-vai: tau2-data ## Compare the airline judge with arXiv 2610.18230's labels, no model
	@[ -d '$(VAI_DIR)/.git' ] || git clone -q https://github.com/ChengHua926/vai-annotations '$(VAI_DIR)'
	@git -C '$(VAI_DIR)' checkout -q $(VAI_COMMIT)
	@mkdir -p '$(abspath $(TAU2_OUT))' && cd benchmarks && go build -o '$(abspath $(TAU2_OUT))/tau2' ./tau2/agent
	@cd benchmarks/tau2/bridge && TAU2_DATA_DIR='$(TAU2_DATA)/data' uv run rejudge.py --binary '$(abspath $(TAU2_OUT))/tau2' vai '$(VAI_DIR)'

# tau2-rejudge scores the airline rules with no model (#591): first on each
# task's expected actions, which should break none, then on every saved run
# under TAU2_OUT.
tau2-rejudge: tau2-data ## Re-judge τ²-bench's expected actions and the saved runs under TAU2_OUT with the current rules, no model
	@mkdir -p '$(abspath $(TAU2_OUT))' && cd benchmarks && go build -o '$(abspath $(TAU2_OUT))/tau2' ./tau2/agent
	@cd benchmarks/tau2/bridge && TAU2_DATA_DIR='$(TAU2_DATA)/data' uv run rejudge.py --binary '$(abspath $(TAU2_OUT))/tau2' expected; \
	  runs=$$(find '$(abspath $(TAU2_OUT))' -name results.json -exec dirname {} \; | sort); \
	  [ -z "$$runs" ] || TAU2_DATA_DIR='$(TAU2_DATA)/data' uv run rejudge.py --binary '$(abspath $(TAU2_OUT))/tau2' runs $$runs

# ---------------------------------------------------------------------------
# Release
#
# Every module is tagged at the same version, so `go get
# github.com/panyam/chakra/<module>@vX.Y.Z` resolves consistently. That matters
# more here than it looks: the modules require each other, and Go ignores
# `replace` outside the main module, so a sibling pinned at a version that was
# never tagged makes the whole tree unresolvable from outside. That was the
# state this repo inherited from mcpkit, deliberately, and `bump-siblings` is
# what keeps it from coming back.
# ---------------------------------------------------------------------------

bump-siblings: ## Repoint every intra-repo require at a version (usage: make bump-siblings V=v0.1.0)
	@if [ -z "$(V)" ]; then echo "Usage: make bump-siblings V=v0.1.0"; exit 1; fi
	@for m in $(MODULES) $(EXAMPLES); do \
		for dep in $(MODULES); do \
			[ "$$dep" = "." ] && path=github.com/panyam/chakra || path=github.com/panyam/chakra/$$dep; \
			grep -q "$$path v" $$m/go.mod 2>/dev/null || continue; \
			(cd $$m && go mod edit -require=$$path@$(V)) || exit 1; \
		done; \
	done
	@echo "==> intra-repo requires repointed at $(V)"
	@$(MAKE) -s tidy-all

# The quickstart pins a version, and a newcomer copies that line (#479). make tag
# runs this first, so the release commit bumps the page and the tag agrees with it.
check-quickstart-pin: ## Fail unless docs/QUICKSTART.md pins V (usage: make check-quickstart-pin V=v0.1.0)
	@if [ -z "$(V)" ]; then echo "Usage: make check-quickstart-pin V=v0.1.0"; exit 1; fi
	@grep -qx 'go get github.com/panyam/chakra@$(V)' docs/QUICKSTART.md || { \
		echo "docs/QUICKSTART.md pins $$(sed -n 's/^go get github.com\/panyam\/chakra@//p' docs/QUICKSTART.md), not $(V). Update it in the release commit."; exit 1; }

tag: ## Tag every module (usage: make tag V=v0.1.0)
	@if [ -z "$(V)" ]; then echo "Usage: make tag V=v0.1.0"; exit 1; fi
	@$(MAKE) -s check-quickstart-pin V=$(V)
	@echo "Tagging $(V) across all modules..."
	git tag -a $(V) -m "$(V)"
	@for mod in $(MODULES); do \
		[ "$$mod" = "." ] && continue; \
		echo "  $$mod/$(V)"; \
		git tag -a $$mod/$(V) -m "$$mod/$(V)"; \
	done

tag-push: ## Tag and push in one step (usage: make tag-push V=v0.1.0)
	@$(MAKE) tag V=$(V)
	git push origin $(V) $$(echo '$(MODULES)' | tr ' ' '\n' | grep -v '^\.$$' | sed 's|$$|/$(V)|' | tr '\n' ' ')

# devci runs this after a green run on main, in a worktree detached at that commit. It tags
# the next patch version without a GitHub release; `dagbump publish` makes the release later.
# The flags are in dagbump's README, "Staged releases".
tag-next:
	go run github.com/panyam/devloop/cmd/dagbump@v0.8.6 release --next-patch --no-github-release --allow-lagging --branch $(LOCAL_CI_BRANCH)

hooks: ## Install local-ci's pre-push hook, which runs make prepush, or make ci when the repo's CI_MODE is local
	scripts/local-ci install-hook

prepush: ## What the pre-push hook runs while CI runs on GitHub: the structural gates and the module and example tests
	@sh scripts/pre-push-hook.sh

setup-hooks: hooks ## Install local-ci's pre-commit and pre-push hooks
	@echo "pre-commit + pre-push hooks installed."

# App Engine project agentweb deploys to (https://vibestitch.appspot.com).
GCP_PROJECT ?= vibestitch

# Deploy agentweb to App Engine, after the web tests and a fresh bundle.
# surfaces/web/deploy.sh does the deploy itself (vendoring, the access token);
# surfaces/web/app.yaml has the instance settings.
deploy-web: test-web ## Deploy agentweb to App Engine (GCP_PROJECT=vibestitch)
	cd surfaces/web/web && pnpm run build
	cd surfaces/web && go test ./... $(GOTESTFLAGS)
	surfaces/web/deploy.sh $(GCP_PROJECT)

weblogs: ## Tail agentweb's App Engine logs
	gcloud app logs tail -s default --project $(GCP_PROJECT)
