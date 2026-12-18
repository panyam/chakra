package a2a

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"

	spec "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	agent "github.com/panyam/chakra"
)

// ServeConfig configures Serve.
type ServeConfig struct {
	// Runner answers each message. Required. Run is stateless over the
	// history it gets, so one Runner serves concurrent tasks.
	Runner *agent.Runner

	// Card is the AgentCard callers fetch. Required, with a Name. The host
	// writes the description, the skills and any securitySchemes. The host
	// also checks the credentials, by wrapping the returned handler.
	Card *spec.AgentCard

	// URL is the public URL of the returned handler. When Card lists no
	// interfaces, Serve adds one JSON-RPC interface at URL.
	URL string

	// HandlerOptions pass through to a2asrv.NewHandler, for a task store,
	// limits or logging.
	HandlerOptions []a2asrv.RequestHandlerOption
}

// Serve returns an http.Handler that answers A2A callers with cfg.Runner. It
// serves the card at /.well-known/agent-card.json, and JSON-RPC on every
// other path. A host that never mounts it has no A2A surface.
//
// Each message/send starts a fresh turn, with the message's text as the only
// user message. The task follows the turn:
//   - working while the turn runs,
//   - completed with the reply as an artifact,
//   - failed with the run error as the status message,
//   - canceled when the caller cancels it.
//
// Serve keeps no history across tasks, even when two share a context id.
func Serve(cfg ServeConfig) (http.Handler, error) {
	if cfg.Runner == nil {
		return nil, fmt.Errorf("a2a: ServeConfig requires a Runner")
	}
	if cfg.Card == nil || cfg.Card.Name == "" {
		return nil, fmt.Errorf("a2a: ServeConfig requires a Card with a Name")
	}
	card := *cfg.Card
	if len(card.SupportedInterfaces) == 0 {
		if cfg.URL == "" {
			return nil, fmt.Errorf("a2a: ServeConfig needs a URL when the Card lists no interfaces")
		}
		card.SupportedInterfaces = []*spec.AgentInterface{spec.NewAgentInterface(cfg.URL, spec.TransportProtocolJSONRPC)}
	}
	mux := http.NewServeMux()
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(&card))
	mux.Handle("/", a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(runnerExecutor{cfg.Runner}, cfg.HandlerOptions...)))
	return mux, nil
}

// runnerExecutor runs one turn per A2A message.
type runnerExecutor struct {
	runner *agent.Runner
}

func (x runnerExecutor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[spec.Event, error] {
	return func(yield func(spec.Event, error) bool) {
		if ec.StoredTask == nil {
			if !yield(spec.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateWorking, nil), nil) {
			return
		}
		text := ""
		if ec.Message != nil {
			text = partsText(ec.Message.Parts)
		}
		res, err := x.runner.Run(ctx, []agent.Message{{Role: agent.RoleUser, Text: text}}, func(agent.Event) {})
		switch {
		case errors.Is(err, context.Canceled):
			yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateCanceled, nil), nil)
			return
		case err != nil:
			yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateFailed,
				spec.NewMessageForTask(spec.MessageRoleAgent, ec, spec.NewTextPart(err.Error()))), nil)
			return
		}
		reply := res.Text
		if res.Structured.Len() > 0 {
			reply = string(res.Structured.Raw())
		}
		if !yield(spec.NewArtifactEvent(ec, spec.NewTextPart(reply)), nil) {
			return
		}
		yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateCompleted, nil), nil)
	}
}

func (runnerExecutor) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[spec.Event, error] {
	return func(yield func(spec.Event, error) bool) {
		yield(spec.NewStatusUpdateEvent(ec, spec.TaskStateCanceled, nil), nil)
	}
}
