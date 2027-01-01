AGENT := helpdesk
include ../common/agent.mk

# The person desk signs in as: maya or omar.
AS ?= maya

# make serve-desk writes the agent's token for each person here. bin is ignored.
DESK_TOKENS = $(REPO_DIR)/bin/helpdesk-tokens

serve-desk: ## Run the fake helpdesk MCP server on http://localhost:8789/mcp, as make dev does
	@cd $(AGENTS_DIR) && go run ./helpdesk/cmd/serve -tokens $(DESK_TOKENS)

desk: ## Chat with the helpdesk in agentchat as AS=maya or AS=omar (LIVE=<connection>; needs make serve-desk or make dev running)
	@[ -n "$(LIVE)" ] || { echo "make desk needs LIVE, a connection from make profiles"; exit 2; }
	@[ -f "$(DESK_TOKENS)/$(AS)" ] || { echo "no token for $(AS): start make serve-desk or make dev first"; exit 2; }
	@cfg="$(AGENTS_DIR)/.chat-helpdesk-desk.json" && \
	  python3 -c 'import json,sys; c=json.load(open(sys.argv[1])); c["connections"]=json.load(open(sys.argv[2]))["connections"]; json.dump(c,open(sys.argv[3],"w"),indent=2)' $(CURDIR)/agentchat.json $(profile_path) "$$cfg" && \
	  cd $(REPO_DIR)/surfaces/chat && HELPDESK_TOKEN="$$(cat $(DESK_TOKENS)/$(AS))" go run . --config "$$cfg" --active $(LIVE)

.PHONY: serve-desk desk
