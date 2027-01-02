// Package procedure runs a job whose steps are part code and part model (#640).
//
// Say a shop's agent handles refunds. Code can count the days since delivery
// and work out the amount, and gets both right every time. Only a model can
// tell from "it drips" that the kettle is faulty. A procedure is a
// durable.Workflow with both kinds of step: durable.Step for the code, and Ask
// for one typed question to a model. Run starts it from a tool, or takes it up
// again after a restart.
//
// A step that needs tools or several model calls runs a Runner inside
// durable.Step.
package procedure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/durable"
	"github.com/panyam/mcpkit/core"
)

// stopKey is the context key for Run's way to end a run with nothing recorded.
type stopKey struct{}

// Run runs the workflow registered as name on e, and returns its output. id
// names this job. A finished id returns its recorded output without running
// anything, and one that a restart cut short goes on from its last finished
// step. So build id from everything the answer depends on, such as the
// ticket's text, and a changed ticket is a new job. input is recorded when the
// job starts, and a later call with the same id ignores its own.
//
// When two calls run one id at once, each step's first result counts and both
// return the same output. Both may run a step before either records it.
//
// A workflow that waits for a signal gives durable.ErrWaiting. An error the
// workflow returns is recorded and final for that id. An Ask that got no
// answer is not recorded, so the next Run asks again.
func Run[T any](ctx context.Context, e *durable.Engine, id, name string, input any) (T, error) {
	var out T
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	ctx = context.WithValue(ctx, stopKey{}, stop)

	st, err := e.Start(ctx, id, name, input)
	// Each conflict means the other run recorded a step, so this ends.
	for errors.Is(err, durable.ErrExists) || errors.Is(err, durable.ErrConflict) {
		st, err = e.Resume(ctx, id)
	}
	switch {
	case err != nil && ctx.Err() != nil:
		return out, context.Cause(ctx)
	case err != nil:
		return out, err
	case st.State == durable.StateWaiting:
		return out, fmt.Errorf("procedure %q: %w %v", name, durable.ErrWaiting, st.Waiting)
	case st.State == durable.StateFailed:
		return out, fmt.Errorf("procedure %q: %s", name, st.Error)
	}
	if err := json.Unmarshal(st.Output, &out); err != nil {
		return out, fmt.Errorf("procedure %q: decoding the output: %w", name, err)
	}
	return out, nil
}

// Question is what Ask puts to the model. Provider is required. Its calls
// happen outside any turn, so TurnResult.Usage leaves them out, and an
// eval.Meter around Provider counts them.
type Question struct {
	Provider     agent.Provider
	Instructions string
	Text         string
}

// attempts is how many answers Ask takes before it gives up. The second try
// reads what was wrong with the first.
const attempts = 2

// Ask puts one question to a model as the step called name, and returns its
// answer as a T. The answer has to match T's JSON schema, so a field tagged
// `jsonschema:"enum=yes,enum=no"` takes no other word. Like any step, it runs
// once, and a replay returns the recorded answer.
//
// It fails when the provider does, or when no answer matches. Under Run, that
// stops the procedure with nothing recorded. An outage then never becomes the
// job's answer.
func Ask[T any](ctx context.Context, x *durable.Exec, name string, q Question) (T, error) {
	return durable.Step(ctx, x, name, func(ctx context.Context) (T, error) {
		v, err := ask[T](ctx, q)
		if err == nil {
			return v, nil
		}
		err = fmt.Errorf("procedure: step %q: %w", name, err)
		if stop, ok := ctx.Value(stopKey{}).(context.CancelCauseFunc); ok {
			stop(err)
		}
		return v, err
	})
}

func ask[T any](ctx context.Context, q Question) (T, error) {
	var v T
	if q.Provider == nil {
		return v, errors.New("the question has no Provider")
	}
	schema := json.RawMessage(core.GenerateSchema[T]())
	var doc any
	if err := json.Unmarshal(schema, &doc); err != nil {
		return v, fmt.Errorf("the answer's schema: %w", err)
	}
	compiled, err := core.CompileSchema(doc)
	if err != nil {
		return v, fmt.Errorf("the answer's schema: %w", err)
	}
	msgs := []agent.Message{{Role: agent.RoleUser, Text: q.Text}}
	var wrong error
	for range attempts {
		resp, err := q.Provider.Generate(ctx, agent.ProviderRequest{
			Instructions: q.Instructions, Messages: msgs, ResponseSchema: core.NewRawJSON(schema),
		})
		if err != nil {
			return v, err
		}
		text := unfence(resp.Text)
		if wrong = check(text, compiled); wrong == nil {
			return v, json.Unmarshal([]byte(text), &v)
		}
		msgs = append(msgs,
			agent.Message{Role: agent.RoleAssistant, Text: resp.Text},
			agent.Message{Role: agent.RoleUser, Text: "That answer doesn't match the JSON schema: " + wrong.Error() + ". Reply with only a JSON document that matches it."})
	}
	return v, fmt.Errorf("no answer matched the schema: %w", wrong)
}

func check(text string, schema *core.CompiledSchema) error {
	if !json.Valid([]byte(text)) {
		return errors.New("it is not valid JSON")
	}
	errs := schema.Validate(json.RawMessage(text))
	if errs == nil || len(errs.Errors) == 0 {
		return nil
	}
	first := errs.Errors[0]
	return fmt.Errorf("%s: %s", first.Path, first.Message)
}

// unfence takes off the ```json fence that some models put around an answer.
func unfence(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		s = strings.TrimSuffix(strings.TrimPrefix(rest, "json"), "```")
	}
	return strings.TrimSpace(s)
}
