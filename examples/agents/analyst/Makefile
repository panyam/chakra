AGENT := analyst
include ../common/agent.mk

fetch-bird: ## Download the BIRD mini-dev slice the bird ladder reads (LADDER=bird), a few MB, checked against pinned hashes
	@cd $(AGENTS_DIR) && go run ./analyst/fetchbird
.PHONY: fetch-bird
