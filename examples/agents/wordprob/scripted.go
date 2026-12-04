package wordprob

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// Scripted is a stand-in model for CI. It has three habits, one for each
// step after bare to correct, so the ladder climbs 25, 40, 45, 50:
//
//   - Asked for the answer alone, it gets the odd-numbered problems wrong,
//     as a model does on a problem with several steps.
//   - Working step by step, it gets all but ten right. On the problems
//     whose ID ends in 1 it misreads the question, unless the draw is
//     seeded with a seed other than 0, so four of five draws in a vote get
//     them right. On those ending in 6 it slips on the arithmetic, and
//     writes the slip as an equation, in every draw but one in five (seed
//     ending in 4 or 9). So the vote keeps the slip, and a vote that checks
//     the equations throws it out.
//   - Shown solved problems like the one asked (the examples ladder), it
//     reads the question right, which fixes the misreads, but not the
//     slips. So that ladder climbs 40, 45, and its checked vote 50.
//   - With the calc tool, it computes the answer with the tool, which fixes
//     the slips. It still misreads the same questions.
//   - Asked for smaller questions first (the decompose ladder), it lists
//     two and answers them. Solving the problem after them fixes the
//     slips, but not the misreads, so that ladder climbs 40, 45.
//   - Asked for one step at a time, it writes one equation, then an answer
//     line with the equation's result. The first of each three draws (seed
//     divisible by 3) carries a habit. On the problems ending in 6 its
//     equation slips, and only the search's arithmetic check catches that.
//     On those ending in 1 its answer line misreads, and only its judge
//     catches that, since as a judge it notices misreads and nothing else.
//   - Leading the steer step, it asks for three first lines, finishes the
//     first whose arithmetic holds, and answers with what finish returned.
//   - Asked to finish steps that end in an equation, it answers with the
//     equation's result, so MCTS's rollouts from a right first line are
//     right.
//   - Checking another model's solution for the cascade, it notices a
//     misread and nothing else, as it does when judging the search.
//   - Asked for logprobs, it is sure of an answer it got right and unsure
//     of one it got wrong, so the cascade's logprob gate escalates exactly
//     its mistakes.
//
// Only a live run says what a real model does.
func Scripted() agent.Provider { return scripted{} }

type scripted struct{}

// ProviderCapabilities says the stand-in takes a seed, so the vote's draws
// differ.
func (scripted) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Seed: true}
}

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return chakratest.NewStubProvider(s.withLogprobs(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return chakratest.NewStubProvider(s.withLogprobs(req)).Generate(ctx, req)
}

// withLogprobs is reply, with two tokens of logprobs when the request asks:
// the text through "Answer:", and the rest. The rest is likely when the
// answer is right, and unlikely when it's wrong.
func (s scripted) withLogprobs(req agent.ProviderRequest) chakratest.StubTurn {
	t := s.reply(req)
	p := theProblem(req.Messages)
	i := strings.LastIndex(t.Text, "Answer:")
	if req.Logprobs == nil || p == nil || i < 0 {
		return t
	}
	got, _ := answerOf(t.Text)
	want, _ := strconv.ParseFloat(p.Answer, 64)
	sure := -0.01
	if got != want {
		sure = -2
	}
	cut := i + len("Answer:")
	t.Logprobs = []agent.TokenLogprob{{Token: t.Text[:cut], Logprob: -0.01}, {Token: t.Text[cut:], Logprob: sure}}
	return t
}

func (scripted) reply(req agent.ProviderRequest) chakratest.StubTurn {
	p := theProblem(req.Messages)
	if p == nil {
		return chakratest.StubTurn{Text: "I don't know."}
	}
	n, _ := strconv.ParseFloat(p.Answer, 64)
	if req.Instructions == checkInstructions {
		return checkReply(req.Messages, p, n)
	}
	if t, ok := searchReply(req, p, n); ok {
		return t
	}
	misreads := p.ID%10 == 1 && (req.Seed == nil || *req.Seed == 0) && !shown(req.Messages)
	if strings.Contains(req.Instructions, planRules) {
		return chakratest.StubTurn{Text: "1. What do we know?\n2. What follows from it?"}
	}
	decomposed := strings.Contains(req.Messages[0].Text, "\n\nFirst, ")
	if decomposed && req.Messages[len(req.Messages)-1].Text != finalPart {
		return chakratest.StubTurn{Text: "Answer: 1"}
	}
	if strings.Contains(req.Instructions, calcRules) {
		if last := req.Messages[len(req.Messages)-1]; last.Role == agent.RoleTool {
			return chakratest.StubTurn{Text: "Answer: " + strings.TrimSpace(last.Text)}
		}
		if misreads {
			n++
		}
		args, _ := json.Marshal(map[string]string{"expr": strconv.FormatFloat(n, 'f', -1, 64) + " * 1"})
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: "c1", Name: "calc", Args: core.NewRawJSON(args)}}}
	}
	wrong := p.ID%2 == 1
	if strings.Contains(req.Instructions, "step by step") {
		if p.ID%10 == 6 && !decomposed && (req.Seed == nil || *req.Seed%5 != 4) {
			num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
			return chakratest.StubTurn{Text: num(n-1) + " + 1 = " + num(n+1) + "\nAnswer: " + num(n+1)}
		}
		wrong = misreads
	}
	if wrong {
		n++
	}
	return chakratest.StubTurn{Text: "Answer: " + strconv.FormatFloat(n, 'f', -1, 64)}
}

// checkReply is the cascade judge's verdict on the solution after
// "Solution:". It says no only to a wrong answer on a problem it misreads.
func checkReply(msgs []agent.Message, p *problem, n float64) chakratest.StubTurn {
	text := msgs[len(msgs)-1].Text
	got, _ := answerOf(text[strings.LastIndex(text, "Solution:")+1:])
	if got != n && p.ID%10 == 1 {
		return chakratest.StubTurn{Text: "It misreads the question.\nVerdict: no"}
	}
	return chakratest.StubTurn{Text: "Verdict: yes"}
}

// searchReply answers the search's step and judge prompts.
func searchReply(req agent.ProviderRequest, p *problem, n float64) (chakratest.StubTurn, bool) {
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	switch req.Instructions {
	case stepInstructions:
		habit := req.Seed != nil && *req.Seed%3 == 0
		prompt := req.Messages[len(req.Messages)-1].Text
		if strings.Contains(prompt, "(none yet)") {
			got := n
			if habit && p.ID%10 == 6 {
				got++
			}
			return chakratest.StubTurn{Text: num(n-1) + " + 1 = " + num(got)}, true
		}
		got := n
		if i := strings.LastIndex(prompt, "= "); i >= 0 {
			got, _ = strconv.ParseFloat(firstLine(strings.Fields(prompt[i+2:])[0]), 64)
		}
		if habit && p.ID%10 == 1 {
			got++
		}
		return chakratest.StubTurn{Text: "Answer: " + num(got)}, true
	case cotInstructions:
		prompt := req.Messages[len(req.Messages)-1].Text
		i := strings.LastIndex(prompt, "= ")
		if !strings.Contains(prompt, "\n\nSteps so far:\n") || i < 0 {
			return chakratest.StubTurn{}, false
		}
		return chakratest.StubTurn{Text: "Answer: " + strings.Fields(prompt[i+2:])[0]}, true
	case steerInstructions:
		return steerReply(req.Messages), true
	case judgeInstructions:
		steps := req.Messages[len(req.Messages)-1].Text
		steps = strings.TrimSuffix(strings.TrimSpace(steps), "Is the last step correct?")
		if got, ok := finalAnswer(lastLine(steps)); ok && got != n && p.ID%10 == 1 {
			return chakratest.StubTurn{Text: "no"}, true
		}
		return chakratest.StubTurn{Text: "yes"}, true
	}
	return chakratest.StubTurn{}, false
}

// steerReply leads the steer step: propose from nothing, finish the first
// line whose arithmetic holds, and give the answer finish returned.
func steerReply(msgs []agent.Message) chakratest.StubTurn {
	call := func(name, steps string) chakratest.StubTurn {
		args, _ := json.Marshal(map[string]string{"steps": steps})
		return chakratest.StubTurn{ToolCalls: []agent.ToolCall{{ID: name, Name: name, Args: core.NewRawJSON(args)}}}
	}
	last := msgs[len(msgs)-1]
	if last.Role != agent.RoleTool {
		return call("propose", "")
	}
	if i := strings.LastIndex(last.Text, "\n\nAnswer: "); i >= 0 {
		return chakratest.StubTurn{Text: "Answer: " + strings.TrimSuffix(strings.Fields(last.Text[i+len("\n\nAnswer: "):])[0], ".")}
	}
	for _, line := range strings.Split(last.Text, "\n") {
		if line != "" && !strings.Contains(line, "[arithmetic wrong]") {
			return call("finish", listMark.ReplaceAllString(line, ""))
		}
	}
	return chakratest.StubTurn{Text: "The worker proposed nothing right."}
}

// shown says the worked-examples step put solved problems in front of the
// problem.
func shown(msgs []agent.Message) bool {
	for _, m := range msgs {
		if strings.Contains(m.Text, exampleSource) {
			return true
		}
	}
	return false
}

// theProblem is the problem the conversation asks, or nil.
func theProblem(msgs []agent.Message) *problem {
	ps, _ := problems()
	more, _ := mathProblems()
	ps = append(ps, more...)
	for _, m := range msgs {
		if m.Role != agent.RoleUser {
			continue
		}
		for i := range ps {
			if strings.Contains(m.Text, ps[i].Question) {
				return &ps[i]
			}
		}
	}
	return nil
}
