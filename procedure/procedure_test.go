package procedure_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/durable"
	"github.com/panyam/chakra/procedure"
)

type sorted struct {
	Reason string `json:"reason" jsonschema:"enum=faulty,enum=changed_mind"`
}

// refund sorts a message with the model, and then decides in code. decide may
// fail or cancel, and is the step after the model's.
func refund(p agent.Provider, decide func(ctx context.Context, reason string) (string, error)) durable.Workflow {
	return func(ctx context.Context, x *durable.Exec) (any, error) {
		var msg string
		if err := x.Input(&msg); err != nil {
			return nil, err
		}
		s, err := procedure.Ask[sorted](ctx, x, "reason", procedure.Question{Provider: p, Instructions: "Sort it.", Text: msg})
		if err != nil {
			return nil, err
		}
		return durable.Step(ctx, x, "decide", func(ctx context.Context) (string, error) { return decide(ctx, s.Reason) })
	}
}

func full(_ context.Context, reason string) (string, error) { return "refund, " + reason, nil }

func engine(j durable.JournalStore, wf durable.Workflow) *durable.Engine {
	e := durable.New(j)
	e.Register("refund", "v1", wf)
	return e
}

func run(ctx context.Context, e *durable.Engine, id string) (string, error) {
	return procedure.Run[string](ctx, e, id, "refund", "it drips")
}

// The program dies between the model's step and the code's. The next one has
// the same journal, and a model with nothing to say.
func TestARestartDoesNotAskTheModelAgain(t *testing.T) {
	j := durable.NewMemoryJournal()
	ctx, die := context.WithCancel(t.Context())
	_, err := run(ctx, engine(j, refund(chakratest.NewStubProvider(chakratest.StubTurn{Text: `{"reason":"faulty"}`}),
		func(ctx context.Context, _ string) (string, error) { die(); return "", ctx.Err() })), "T103")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the first run gave %v, want cancelled", err)
	}
	silent := chakratest.NewStubProvider()
	second := engine(j, refund(silent, full))
	for range 2 {
		if got, err := run(t.Context(), second, "T103"); err != nil || got != "refund, faulty" {
			t.Errorf("got %q, %v", got, err)
		}
	}
	if n := len(silent.Requests()); n != 0 {
		t.Errorf("asked the model %d more times", n)
	}
}

func TestAnOutageIsNotTheAnswer(t *testing.T) {
	down := errors.New("503")
	e := engine(durable.NewMemoryJournal(), refund(chakratest.NewStubProvider(
		chakratest.StubTurn{Err: down}, chakratest.StubTurn{Text: `{"reason":"faulty"}`}), full))
	if _, err := run(t.Context(), e, "T103"); !errors.Is(err, down) {
		t.Fatalf("got %v, want the provider's error", err)
	}
	if got, err := run(t.Context(), e, "T103"); err != nil || got != "refund, faulty" {
		t.Errorf("after the outage: %q, %v", got, err)
	}
}

func TestAWrongAnswerGetsOneMoreTry(t *testing.T) {
	bad, good := chakratest.StubTurn{Text: `{"reason":"angry"}`}, chakratest.StubTurn{Text: "```json\n{\"reason\":\"faulty\"}\n```"}
	p := chakratest.NewStubProvider(bad, good, bad, bad, good)
	e := engine(durable.NewMemoryJournal(), refund(p, full))
	if got, err := run(t.Context(), e, "T103"); err != nil || got != "refund, faulty" {
		t.Errorf("got %q, %v", got, err)
	}
	if msgs := p.Requests()[1].Messages; len(msgs) != 3 || !strings.Contains(msgs[2].Text, "/reason") {
		t.Errorf("the second try read %+v", msgs)
	}
	if got, err := run(t.Context(), e, "T104"); err == nil {
		t.Errorf("two wrong answers gave %q", got)
	}
	if got, err := run(t.Context(), e, "T104"); err != nil || got != "refund, faulty" {
		t.Errorf("the next run gave %q, %v", got, err)
	}
}

func TestAWorkflowsOwnErrorIsFinal(t *testing.T) {
	var ran atomic.Int32
	e := engine(durable.NewMemoryJournal(), refund(chakratest.NewStubProvider(chakratest.StubTurn{Text: `{"reason":"faulty"}`}),
		func(context.Context, string) (string, error) { ran.Add(1); return "", errors.New("no delivery date") }))
	for range 2 {
		if _, err := run(t.Context(), e, "T103"); err == nil || !strings.Contains(err.Error(), "no delivery date") {
			t.Errorf("got %v", err)
		}
	}
	if ran.Load() != 1 {
		t.Errorf("the step ran %d times", ran.Load())
	}
}

func TestAWaitingProcedure(t *testing.T) {
	e := engine(durable.NewMemoryJournal(), func(_ context.Context, x *durable.Exec) (any, error) {
		return durable.Await[string](x, "lead")
	})
	if _, err := run(t.Context(), e, "T107"); !errors.Is(err, durable.ErrWaiting) || !strings.Contains(err.Error(), "lead") {
		t.Errorf("got %v, want waiting on the lead", err)
	}
	if err := e.Signal(t.Context(), "T107", "lead", "yes"); err != nil {
		t.Fatal(err)
	}
	if got, err := run(t.Context(), e, "T107"); err != nil || got != "yes" {
		t.Errorf("after the signal: %q, %v", got, err)
	}
}

// turnstile answers each call differently, so two runs agree only if they
// share one recorded answer.
type turnstile struct {
	agent.Provider
	n atomic.Int32
}

func (p *turnstile) Generate(context.Context, agent.ProviderRequest) (*agent.ProviderResponse, error) {
	reason := []string{"faulty", "changed_mind"}[p.n.Add(1)%2]
	return &agent.ProviderResponse{Text: fmt.Sprintf(`{"reason":%q}`, reason)}, nil
}

func TestRunsOfOneJobAgree(t *testing.T) {
	for range 50 {
		e := engine(durable.NewMemoryJournal(), refund(&turnstile{}, full))
		var got [4]string
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				var err error
				if got[i], err = run(t.Context(), e, "T103"); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		for _, g := range got {
			if g == "" || g != got[0] {
				t.Fatalf("four runs gave %q", got)
			}
		}
	}
}
