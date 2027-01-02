# examples/agents/common/agent.mk
#
# Shared make targets for one agent. An agent's Makefile is two lines:
#
#   AGENT := codeq
#   include ../common/agent.mk
#
# Run them from the agent's directory: make tui, make walk LIVE=haiku, make
# exercise. AGENT defaults to the directory's name.
#
# LIVE names a connection in PROFILE, an agentchat config, which defaults to
# ~/.chakra/exercise-agents.json. Without LIVE, a target runs on the
# agent's scripted stand-in model.
#
# MODELS lists connections cheapest first, such as MODELS=haiku,sonnet. The
# first runs every step, as LIVE does, and a step that escalates hands the
# case to the next (analyst's frontier step). Each entry is a connection, and
# a connection pins its exact model and effort, so one model at two efforts
# is two entries. A list means base model then escalations. It differs from
# declaire's ARMS=, which runs each model on its own. LIVE=haiku
# FRONTIER=sonnet is shorthand for MODELS=haiku,sonnet.

AGENT   ?= $(notdir $(CURDIR))
AGENT_MK_DIR := $(dir $(lastword $(MAKEFILE_LIST)))
AGENTS_DIR   := $(abspath $(AGENT_MK_DIR)..)
REPO_DIR     := $(abspath $(AGENTS_DIR)/../..)
include $(REPO_DIR)/scripts/home.mk
PROFILE ?= $(EXERCISE_PROFILE)
profile_path  = $(abspath $(patsubst ~/%,$(HOME)/%,$(PROFILE)))
live_flags    = $(if $(LIVE),-live '$(LIVE)') $(if $(FRONTIER),-frontier '$(FRONTIER)') $(if $(MODELS),-models '$(MODELS)') $(if $(LIVE)$(FRONTIER)$(MODELS),-profile $(profile_path))
record_name   = $(or $(LIVE),$(firstword $(subst $(comma), ,$(MODELS))))
comma        := ,
walk          = cd $(AGENTS_DIR) && go run ./cmd/walk -agent $(AGENT) $(live_flags)

help: ## List this agent's targets
	@grep -hE '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

tui: ## Walk the ladder in a styled terminal UI (LIVE=<connection> for a real model)
	@$(walk) --tui $(ARGS)

note: ## Walk the ladder in notebook mode: a cell per step, scroll back to compare
	@$(walk) --note $(ARGS)

walk: ## Walk the ladder in plain text, Enter at each step
	@$(walk) $(ARGS)

serve: ## Walk the ladder in a browser on http://localhost:8765
	@$(walk) --serve :8765 $(ARGS)

record: ## Record a full walk on LIVE (or MODELS' first entry) to walk-<connection>.json, with no prompts
	@[ -n "$(record_name)" ] || { echo "make record needs LIVE or MODELS, such as LIVE=haiku"; exit 2; }
	@$(walk) --non-interactive --record $(CURDIR)/walk-$(record_name).json

walk-md: ## Render walk-<LIVE>.json to WALK.md, with no model calls
	@[ -n "$(record_name)" ] || { echo "make walk-md needs LIVE or MODELS, the connections the walk was recorded on"; exit 2; }
	@$(walk) --doc md --from $(CURDIR)/walk-$(record_name).json > $(CURDIR)/WALK.md
	@echo "wrote WALK.md"

exercise: ## Run the whole ladder and print its table (CASES=1 prints failing cases, REPEATS=3 runs each case 3 times, LADDER=<name> runs another ladder, ROWS=<file> writes each step's rows per tag, JOURNAL=<file> resumes a stopped run)
	@cd $(AGENTS_DIR) && go run ./cmd/exercise -agent $(AGENT) $(if $(CASES),-cases) $(if $(QUIET),-quiet) $(if $(REPEATS),-repeats $(REPEATS)) $(if $(PAR),-par $(PAR)) $(if $(LADDER),-ladder $(LADDER)) $(if $(ROWS),-rows $(abspath $(ROWS))) $(if $(JOURNAL),-journal $(abspath $(JOURNAL))) $(live_flags)

calibrate: ## Run one step K times per case on each LIVE connection (LIVE=a,b,c), and print pass@1 against pass@k (K=16, STEP=<name>, PAR=4 for parallel cases, JOURNAL=<file> resumes a stopped run)
	@cd $(AGENTS_DIR) && go run ./cmd/exercise -agent $(AGENT) -calibrate $(or $(K),16) $(if $(PAR),-par $(PAR)) $(if $(STEP),-step '$(STEP)') $(if $(LADDER),-ladder $(LADDER)) $(if $(QUIET),-quiet) $(if $(JOURNAL),-journal $(abspath $(JOURNAL))) $(if $(LIVE),-live '$(LIVE)' -profile $(profile_path))

chat: ## Chat with the ladder's last step in agentchat (LIVE picks the connection)
	@cfg="$(AGENTS_DIR)/.chat-$(AGENT).json" && \
	  (cd $(AGENTS_DIR) && go run ./cmd/exercise -agent $(AGENT) -chat-config "$$cfg" -profile $(profile_path)) && \
	  echo "agentchat config: $$cfg" && \
	  cd $(REPO_DIR)/surfaces/chat && go run . --config "$$cfg" $(if $(LIVE),--active $(LIVE))

profiles: ## List the connections in PROFILE
	@cd $(AGENTS_DIR) && go run ./cmd/exercise -profiles -profile $(profile_path)

test: ## Run this agent's tests
	@go test -race ./...

.DEFAULT_GOAL := help
.PHONY: help tui note walk serve record walk-md exercise calibrate chat profiles test
