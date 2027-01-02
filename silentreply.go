package agent

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// replyTries is how many times the Runner sends one model call when the reply
// goes silent (ErrReplySilent, #796) or breaks off (ErrReplyCut, #806). Sending
// it again is safe, because no tool runs until a reply is complete. It costs the
// call's tokens a second time, so it happens once, whichever way the reply failed.
const replyTries = 2

// cutWait is how long the Runner waits before it sends a cut call again. A
// server that restarts cuts its replies, and refuses connections for a moment
// after that. A test shortens it.
var cutWait = time.Second

// callStep makes one step's model call and folds the reply. When the reply goes
// silent or breaks off, it withdraws the text already shown and sends the same request again.
// A failed turn leaves the conversation, so without the retry a dropped
// connection would lose every step before it.
//
// Sentences that HoldSentence let out can't be withdrawn. Asking again would
// say them twice, so then the turn fails.
//
// id is the message id of the reply it returns. Each try gets its own.
func (r *Runner) callStep(ctx context.Context, prov Provider, req ProviderRequest, step int, ids *messageIDs, emit func(Event)) (resp *ProviderResponse, stopped stoppedReply, id string, err error) {
	for try := 1; ; try++ {
		stream, err := prov.Stream(ctx, req)
		id = ids.next()
		var kept string
		if err == nil {
			resp, stopped, err = r.consumeStream(ctx, stream, step, withMessageID(emit, id))
			stream.Close()
			kept = stopped.kept
		}
		if err == nil {
			return resp, stopped, id, nil
		}
		if kept != "" || !askAgain(ctx, err, try) {
			return nil, stoppedReply{}, id, err
		}
		emit(Event{Kind: EventTextWithdrawn, Step: step, MessageID: id, Reason: fmt.Sprintf("%v, so it is asked again", err)})
	}
}

// generate is p.Generate with callStep's retry.
func generate(ctx context.Context, p Provider, req ProviderRequest) (*ProviderResponse, error) {
	for try := 1; ; try++ {
		resp, err := p.Generate(ctx, req)
		if err == nil || !askAgain(ctx, err, try) {
			return resp, err
		}
	}
}

// askAgain reports whether to send a call again after err, and waits first when
// the reply was cut off.
func askAgain(ctx context.Context, err error, try int) bool {
	if try >= replyTries || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, ErrReplySilent) {
		return true
	}
	if !errors.Is(err, ErrReplyCut) {
		return false
	}
	select {
	case <-time.After(cutWait):
		return true
	case <-ctx.Done():
		return false
	}
}
