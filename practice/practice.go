package practice

import (
	"context"
	"errors"
	"fmt"
	"strings"

	agent "github.com/panyam/chakra"
)

// DefaultMaxRefusals is how many times a practice refuses in one turn when
// Practice.MaxRefusals is zero.
const DefaultMaxRefusals = 3

// Result is what a Check found.
type Result struct {
	// OK reports that the answer meets the practice.
	OK bool
	// Report says what failed. The model reads it after a refusal, so it
	// should hold what the model needs to fix the problem, such as the end of
	// the test output. It is ignored when OK is true.
	Report string
}

// Check judges the turn's answer.
//
// An error means that the check couldn't run, such as a missing program or a
// timeout. It says nothing about the answer, so the model isn't sent back. The
// answer is accepted and marked unverified. A check that ran and didn't like
// what it saw returns a Result with OK false and a nil error.
type Check func(ctx context.Context, info agent.TurnEndInfo) (Result, error)

// OnFail says what a practice does when its check fails.
type OnFail string

const (
	// Continue sends the model back with the check's report, up to
	// MaxRefusals times in a turn. It is the default.
	Continue OnFail = "continue"
	// Report accepts the answer and marks it unverified.
	Report OnFail = "report"
)

// Practice is one check and what to do about its result.
type Practice struct {
	// Name identifies the practice to the model and in
	// agent.TurnResult.Unverified. Required.
	Name string
	// Check judges the answer. Required.
	Check Check
	// OnFail is Continue when empty.
	OnFail OnFail
	// MaxRefusals caps the refusals in one turn. Zero means
	// DefaultMaxRefusals, and a negative value is an error. When the cap is
	// reached and the check still fails, the answer is accepted and marked
	// unverified.
	MaxRefusals int
	// Prompt is a line for the system prompt that tells the model about the
	// practice up front. This package only stores it, and the caller adds it to
	// the prompt.
	Prompt string
}

// Validate reports what is wrong with p.
func (p Practice) Validate() error {
	switch {
	case p.Name == "":
		return errors.New("practice: Name is required")
	case strings.ContainsAny(p.Name, "[]\n"):
		return fmt.Errorf("practice %q: a name can't hold brackets or a newline", p.Name)
	case p.Check == nil:
		return fmt.Errorf("practice %q: Check is required", p.Name)
	case p.MaxRefusals < 0:
		return fmt.Errorf("practice %q: maxRefusals is %d, and it can't be negative", p.Name, p.MaxRefusals)
	}
	switch p.OnFail {
	case "", Continue, Report:
		return nil
	}
	return fmt.Errorf("practice %q: onFail %q: use %q or %q", p.Name, p.OnFail, Continue, Report)
}

// Hook returns p as a turn-end hook. It keeps no state between calls, so one
// hook can serve several turns at once. It counts its refusals from the
// turn's record.
//
// On the turn's last step it accepts a failing answer and marks it, since a
// refusal there would end the turn with agent.ErrMaxSteps and lose the answer.
func (p Practice) Hook() (agent.TurnEndHook, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	limit := p.MaxRefusals
	if limit == 0 {
		limit = DefaultMaxRefusals
	}
	return func(ctx context.Context, info agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
		res, err := p.Check(ctx, info)
		if cerr := ctx.Err(); cerr != nil {
			return agent.TurnEndVerdict{}, cerr
		}
		if err != nil {
			return agent.TurnEndVerdict{Unverified: fmt.Sprintf("%s couldn't run: %v", p.Name, err)}, nil
		}
		if res.OK {
			return agent.TurnEndVerdict{}, nil
		}
		refused := p.refusals(info.Messages)
		var why string
		switch {
		case p.OnFail == Report:
			why = "failed"
		case refused >= limit:
			why = fmt.Sprintf("still failed after %d refusals", refused)
			if refused == 1 {
				why = "still failed after 1 refusal"
			}
		case info.StepsLeft <= 1:
			why = "failed on the turn's last step"
		default:
			return agent.TurnEndVerdict{Continue: p.mark() + fmt.Sprintf(" failed (%d of %d). Fix it, then answer again.\n%s", refused+1, limit, res.Report)}, nil
		}
		return agent.TurnEndVerdict{Unverified: strings.TrimSpace(p.Name + " " + why + "\n" + res.Report)}, nil
	}, nil
}

// mark starts each refusal, so a later call can count them.
func (p Practice) mark() string { return "[" + p.Name + "]" }

// refusals counts p's refusals in a turn's record.
func (p Practice) refusals(msgs []agent.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role == agent.RoleSystem && strings.HasPrefix(m.Text, p.mark()+" failed (") {
			n++
		}
	}
	return n
}

// IfChanged runs check only when changed reports that the turn changed
// something, and is satisfied otherwise. So a turn that answers a question
// doesn't wait for a test run. When changed can't tell and returns an error,
// check runs. Skipping it would switch the practice off without a word.
func IfChanged(changed func(context.Context) (bool, error), check Check) Check {
	return func(ctx context.Context, info agent.TurnEndInfo) (Result, error) {
		if yes, err := changed(ctx); err == nil && !yes {
			return Result{OK: true}, nil
		}
		return check(ctx, info)
	}
}
