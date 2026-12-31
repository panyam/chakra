package hostclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/internal/wire"
	"github.com/panyam/mcpkit/core"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
)

// Session is one conversation on the server. It is safe for concurrent use,
// and several clients can use the same session at once.
type Session struct {
	c  *Client
	id string
}

// ID is the session's id, empty for the server's default session.
func (s *Session) ID() string { return s.id }

// SubmitOptions are a message's optional settings.
type SubmitOptions struct {
	// MessageID is an id for this message, such as a UUID. The turn gets the
	// same id (HostEvent.TurnID). Empty makes a new one. Set it to send a
	// message again after the program itself restarted.
	MessageID string
	// ResponseSchema is a JSON Schema for the turn's final answer. Empty asks
	// for plain text.
	ResponseSchema string
}

// SubmitResult says what happened to a message.
type SubmitResult struct {
	// MessageID is the message's id, and the id of the turn it started.
	MessageID string
	// Steered is true when a turn was already running. The message was queued
	// for that turn, and Submit didn't wait.
	Steered bool
}

// Submit sends the user's message and returns when its turn ends. The turn's
// events arrive on Events. While a turn is running the message steers it, and
// Submit returns at once.
//
// When the connection drops, Submit sends the message again with the same id
// until ctx ends, and the server runs it once. Ending ctx stops the waiting
// and leaves the turn running. Use Cancel to stop the turn.
//
// A turn that Cancel stopped returns an error that matches
// host.ErrTurnCancelled, and a MessageID already used for other text returns
// host.ErrClientMessageIDReused.
func (s *Session) Submit(ctx context.Context, input string, o SubmitOptions) (SubmitResult, error) {
	id := o.MessageID
	if id == "" {
		id = rand.Text()
	}
	res := SubmitResult{MessageID: id}
	for attempt := 1; ; attempt++ {
		resp, err := s.c.rpc.Submit(ctx, connect.NewRequest(&webv1.SubmitRequest{
			SessionId: s.id, Input: input, ResponseSchema: o.ResponseSchema, ClientMessageId: id, By: s.c.by,
		}))
		if err == nil {
			res.Steered = resp.Msg.GetSteered()
			return res, nil
		}
		if ctx.Err() != nil {
			return res, err
		}
		if !dropped(err) {
			switch connect.CodeOf(err) {
			case connect.CodeCanceled:
				err = fmt.Errorf("%w: %w", host.ErrTurnCancelled, err)
			case connect.CodeAlreadyExists:
				err = fmt.Errorf("%w: %w", host.ErrClientMessageIDReused, err)
			}
			return res, err
		}
		if !wait(ctx, s.c.delay(attempt)) {
			return res, err
		}
	}
}

// dropped reports whether err came from the connection rather than from the
// server's own answer, so the same call can work later.
func dropped(err error) bool {
	if connect.CodeOf(err) == connect.CodeUnavailable {
		return true
	}
	return !connect.IsWireError(err) && !refused(err)
}

// refused reports whether the server turned the request away, so sending it
// again gets the same answer.
func refused(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodePermissionDenied, connect.CodeUnauthenticated, connect.CodeUnimplemented:
		// server.Guard and proxies refuse with a plain HTTP status. connect
		// turns 401, 403 and 404 into these codes, and doesn't call them wire
		// errors.
		return true
	case connect.CodeNotFound, connect.CodeInvalidArgument:
		// connect also gives InvalidArgument to a frame that a dropped
		// connection cut short, so it counts only when the server sent it.
		return connect.IsWireError(err)
	}
	return false
}

func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Cancel stops the running turn, and reports whether one was running. turnID
// names the turn (HostEvent.TurnID), so a late press can't stop the turn after
// it. Empty stops whichever turn is running.
func (s *Session) Cancel(ctx context.Context, turnID string) (bool, error) {
	resp, err := s.c.rpc.Cancel(ctx, connect.NewRequest(&webv1.CancelRequest{SessionId: s.id, TurnId: turnID}))
	if err != nil {
		return false, err
	}
	return resp.Msg.GetCancelled(), nil
}

// InterruptCalls stops running tool calls and lets the turn go on. It returns
// the ids of the calls it told to stop, as host.App.InterruptCalls does. No
// callIDs means every running call. An empty result means there was nothing to
// stop, and a stop key can go on to Cancel.
func (s *Session) InterruptCalls(ctx context.Context, turnID string, callIDs ...string) ([]string, error) {
	resp, err := s.c.rpc.InterruptToolCalls(ctx, connect.NewRequest(&webv1.InterruptToolCallsRequest{SessionId: s.id, TurnId: turnID, CallIds: callIDs}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetCallIds(), nil
}

// Links returns the addresses of the session's page that another device, such
// as a phone, can open. They include the address this Client was made with,
// unless it only works on this machine.
func (s *Session) Links(ctx context.Context) (*webv1.GetSessionLinksResponse, error) {
	resp, err := s.c.rpc.GetSessionLinks(ctx, connect.NewRequest(&webv1.GetSessionLinksRequest{SessionId: s.id, Origin: s.c.base}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// Dispatch runs a slash command, such as "/tools", and returns its result. A
// line that names no command returns an error that matches
// host.ErrUnknownCommand, and the caller can submit it as a message. Dispatch
// doesn't retry, since a command could then run twice.
func (s *Session) Dispatch(ctx context.Context, line string) (host.CmdResult, error) {
	return s.DispatchWith(ctx, line, DispatchOptions{})
}

// DispatchOptions are a slash command's optional settings.
type DispatchOptions struct {
	// MessageID is an id for this command. A command that changes the session
	// has it on its HostSessionUpdated event (HostEvent.ClientMessageID), so a
	// client that shows the result itself can skip its own event.
	MessageID string
}

// DispatchWith is Dispatch with options.
func (s *Session) DispatchWith(ctx context.Context, line string, o DispatchOptions) (host.CmdResult, error) {
	resp, err := s.c.rpc.Dispatch(ctx, connect.NewRequest(&webv1.DispatchRequest{SessionId: s.id, Line: line, By: s.c.by, ClientMessageId: o.MessageID}))
	if err != nil {
		return host.CmdResult{}, unknownCommand(err)
	}
	return wire.CommandFromProto(resp.Msg.GetResult()), nil
}

func unknownCommand(err error) error {
	if connect.IsWireError(err) && connect.CodeOf(err) == connect.CodeInvalidArgument {
		return fmt.Errorf("%w: %w", host.ErrUnknownCommand, err)
	}
	return err
}

// Commands lists the session's slash commands.
func (s *Session) Commands(ctx context.Context) ([]*webv1.CommandInfo, error) {
	resp, err := s.c.rpc.ListCommands(ctx, connect.NewRequest(&webv1.ListCommandsRequest{SessionId: s.id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetCommands(), nil
}

// CompleteCommand returns the arguments a command suggests for what the user
// has typed after it. An unknown command returns an error that matches
// host.ErrUnknownCommand.
func (s *Session) CompleteCommand(ctx context.Context, name, prefix string) ([]string, error) {
	resp, err := s.c.rpc.CompleteCommand(ctx, connect.NewRequest(&webv1.CompleteCommandRequest{SessionId: s.id, Name: name, Prefix: prefix}))
	if err != nil {
		return nil, unknownCommand(err)
	}
	return resp.Msg.GetValues(), nil
}

// ErrAskClosed means an approval or question can't be answered, usually
// because another client answered it first.
var ErrAskClosed = errors.New("hostclient: the question is already answered")

// RespondToAsk answers the approval or question that a HostElicitRequest event
// announced, by its AskID. by is this client's label for the others, such as
// "terminal", and empty uses Options.By. The first answer wins, and a later one returns an error that
// matches ErrAskClosed.
func (s *Session) RespondToAsk(ctx context.Context, askID int64, result core.ElicitationResult, by string) error {
	action := wire.AskActionToProto(result.Action)
	if action == webv1.AskAction_ASK_ACTION_UNSPECIFIED {
		return fmt.Errorf("hostclient: %q isn't an action: use accept, decline or cancel", result.Action)
	}
	if by == "" {
		by = s.c.by
	}
	req := &webv1.RespondToAskRequest{SessionId: s.id, AskId: askID, Action: action, By: by}
	if len(result.Content) > 0 {
		var err error
		if req.Content, err = structpb.NewStruct(result.Content); err != nil {
			return fmt.Errorf("hostclient: the answer's content: %w", err)
		}
	}
	_, err := s.c.rpc.RespondToAsk(ctx, connect.NewRequest(req))
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return fmt.Errorf("%w: %w", ErrAskClosed, err)
	}
	return err
}

// Status reads the session's status. It fails at once when the server can't be
// reached or the session doesn't exist, so call it first to check an address
// and an id before Events, which keeps trying. Look in its features before
// relying on a call that an older server may not have.
func (s *Session) Status(ctx context.Context) (*webv1.GetStatusResponse, error) {
	resp, err := s.c.rpc.GetStatus(ctx, connect.NewRequest(&webv1.GetStatusRequest{SessionId: s.id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// SetTitle renames the session. The title must be one line of at most 200
// characters. An empty one clears it, and the next message then sets it.
func (s *Session) SetTitle(ctx context.Context, title string) error {
	_, err := s.c.rpc.UpdateSession(ctx, connect.NewRequest(&webv1.UpdateSessionRequest{
		SessionId:  s.id,
		Session:    &webv1.Session{Title: title},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"title"}},
	}))
	return err
}

// Close stops the session on the server, for every client. A server with a
// session store keeps the conversation, and the next call loads it again. A
// client that only wants to leave ends its Events context instead.
func (s *Session) Close(ctx context.Context) error {
	_, err := s.c.rpc.CloseSession(ctx, connect.NewRequest(&webv1.CloseSessionRequest{SessionId: s.id}))
	return err
}

// Delete closes the session and deletes its conversation for good. The
// server's default session can't be deleted.
func (s *Session) Delete(ctx context.Context) error {
	_, err := s.c.rpc.DeleteSession(ctx, connect.NewRequest(&webv1.DeleteSessionRequest{SessionId: s.id}))
	return err
}

// ResizeProcess sets the terminal size of a process, which a
// HostProcessOutput event names by its Source and ID. All the session's
// clients share the process, so the last size set is the one it has.
func (s *Session) ResizeProcess(ctx context.Context, source, id string, cols, rows int) error {
	_, err := s.c.rpc.ResizeProcess(ctx, connect.NewRequest(&webv1.ResizeProcessRequest{
		SessionId: s.id, Source: source, ProcessId: id, Cols: int32(cols), Rows: int32(rows),
	}))
	return err
}
