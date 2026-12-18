package a2a

import (
	"context"
	"iter"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// remote is a test-double A2A agent. Its card advertises JSON-RPC at
// <url>/invoke, and exec answers every message.
type remote struct {
	url  string
	card *spec.AgentCard
}

func newRemote(t *testing.T, exec a2asrv.AgentExecutor) *remote {
	t.Helper()
	r := &remote{}
	mux := http.NewServeMux()
	mux.Handle("/invoke", a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(exec)))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewAgentCardHandler(
		a2asrv.AgentCardProducerFn(func(context.Context) (*spec.AgentCard, error) { return r.card, nil })))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r.url = srv.URL
	r.card = &spec.AgentCard{
		Name:        "Currency Agent",
		Description: "Converts between currencies.",
		Version:     "1.0.0",
		SupportedInterfaces: []*spec.AgentInterface{
			spec.NewAgentInterface(srv.URL+"/invoke", spec.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills: []spec.AgentSkill{
			{ID: "convert", Name: "convert", Description: "Converts an amount from one currency to another."},
		},
	}
	return r
}

// replyWith is an executor that answers every message with text, as a
// Message rather than a task.
func replyWith(text string) a2asrv.AgentExecutorFunc {
	return func(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[spec.Event, error] {
		return func(yield func(spec.Event, error) bool) {
			yield(spec.NewMessage(spec.MessageRoleAgent, spec.NewTextPart(text)), nil)
		}
	}
}

// scripted is a test-double executor. It records each message it gets, and
// whether Cancel ran.
type scripted struct {
	mu       sync.Mutex
	got      []*spec.Message
	canceled bool
	run      func(ctx context.Context, ec *a2asrv.ExecutorContext, yield func(spec.Event, error) bool)
}

func (s *scripted) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[spec.Event, error] {
	s.mu.Lock()
	s.got = append(s.got, ec.Message)
	s.mu.Unlock()
	return func(yield func(spec.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(spec.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		s.run(ctx, ec, yield)
	}
}

func (s *scripted) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[spec.Event, error] {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	return func(yield func(spec.Event, error) bool) {
		yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateCanceled, nil), nil)
	}
}

func (s *scripted) messages() []*spec.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*spec.Message(nil), s.got...)
}

// endIn ends every task in state. A completed task gets text as an
// artifact, and any other state gets it as the status message.
func endIn(state spec.TaskState, text string) *scripted {
	return &scripted{run: func(_ context.Context, ec *a2asrv.ExecutorContext, yield func(spec.Event, error) bool) {
		if state == spec.TaskStateCompleted {
			if !yield(spec.NewArtifactEvent(ec, spec.NewTextPart(text)), nil) {
				return
			}
			yield(spec.NewStatusUpdateEvent(ec, state, nil), nil)
			return
		}
		yield(spec.NewStatusUpdateEvent(ec, state, spec.NewMessageForTask(spec.MessageRoleAgent, ec, spec.NewTextPart(text))), nil)
	}}
}
