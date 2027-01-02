package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/provider"
)

const (
	openAI     = "https://api.openai.com/v1"
	judgeModel = "gpt-5.4-mini"
)

// liveSide is OpenAI's voice model, and a text model that judges consent.
func liveSide(model string) (agent.Realtime, judge, error) {
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		return nil, nil, fmt.Errorf("a live run needs OPENAI_API_KEY")
	}
	voice, err := provider.NewOpenAIRealtime(provider.OpenAIRealtimeConfig{BaseURL: openAI, APIKey: key, Model: model, Voice: "marin", AudioFormat: provider.AudioPCMU, EndOfSpeech: endOfSpeech})
	if err != nil {
		return nil, nil, err
	}
	text, err := provider.NewResponses(provider.ResponsesConfig{BaseURL: openAI, APIKey: key, Model: judgeModel, ReasoningEffort: "low"})
	if err != nil {
		return nil, nil, err
	}
	return voice, asks(text), nil
}

const judgeRules = `You check a shop's voice agent. It is about to change a customer's order.
You get what the shop's lookups returned, the phone call so far and the change. Use the lookups to tell what an id stands for. Decide two things:
1. The agent told the caller what this change does, and every detail of the change matches what they discussed.
2. After that, the caller agreed to it, in any words. An earlier request alone is not agreement.
The transcript comes from speech, so ignore spelling.
An agent's line that ends in [cut off] has only the words the caller heard before they interrupted. Agreeing partway through an offer counts when those words, with what the caller said themselves, already tell what the change does. What the caller didn't hear, they didn't agree to.
Answer YES or NO on the first line. After NO, add one short line that tells the agent what to do first.`

// asks is a judge that asks a text model.
func asks(p agent.Provider) judge {
	return func(ctx context.Context, facts, talk string, call agent.ToolCall) (bool, string, error) {
		r, err := agent.NewRunner(agent.RunnerConfig{Provider: p, Instructions: judgeRules})
		if err != nil {
			return false, "", err
		}
		res, err := r.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: fmt.Sprintf("The lookups:\n%s\nThe call so far:\n%s\nThe change: %s %s", facts, talk, call.Name, call.Args.Raw())}}, nil)
		if err != nil {
			return false, "", err
		}
		return verdict(res.Text)
	}
}

// verdict parses the judge's answer. Anything unclear is an error, and the
// gate refuses on one.
func verdict(answer string) (ok bool, why string, err error) {
	first, rest, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	switch strings.ToUpper(strings.Trim(first, " .*")) {
	case "YES":
		return true, "", nil
	case "NO":
		return false, strings.TrimSpace(rest), nil
	}
	return false, "", fmt.Errorf("the judge said %q, want YES or NO", answer)
}
