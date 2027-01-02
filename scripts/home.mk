# $(call chakra_file,NEW,OLD) is ~/.chakra/NEW, or ~/.agentchat/OLD when only
# that one exists, as surfaces/profiles picks it (#811).
chakra_file = $(or $(wildcard $(HOME)/.chakra/$(1)),$(wildcard $(HOME)/.agentchat/$(2)),$(HOME)/.chakra/$(1))
EXERCISE_PROFILE := $(call chakra_file,exercise-agents.json,exercise-agents.json)
