AGENT := wordprob
include ../common/agent.mk

sweep: ## Replay the cascade ladder's gates over a finished run's journal (JOURNAL=<path>)
	@go run ./cmd/sweep -journal '$(JOURNAL)' -profile $(profile_path)
