package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	agent "github.com/panyam/chakra"
)

// CutOff wraps an error from reading a reply's body as agent.ErrReplyCut, so the
// Runner sends the call again (#806). Silence keeps its own error. So do a
// cancel and a client's own time limit, since the caller chose to stop there.
//
// A Provider with its own transport calls it on a read that failed after the
// server began to answer, and on io.ErrUnexpectedEOF for a reply that ended
// before its finish marker.
func CutOff(err error) error {
	var nerr net.Error
	switch {
	case errors.Is(err, agent.ErrReplySilent), errors.Is(err, agent.ErrReplyCut),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &nerr) && nerr.Timeout():
		return err
	}
	return fmt.Errorf("%w: %w", agent.ErrReplyCut, err)
}

// decodeReply reads a whole JSON reply from body into v. A body that stops early
// is agent.ErrReplyCut, and one that isn't the right JSON is a plain error. what
// names the reply in both.
func decodeReply(body io.Reader, v any, what string) error {
	err := json.NewDecoder(body).Decode(v)
	if err == nil {
		return nil
	}
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	if !errors.As(err, &syntax) && !errors.As(err, &typ) {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF // an empty body, not the end of a reply
		}
		err = CutOff(err)
	}
	return fmt.Errorf("agent: decode %s: %w", what, err)
}

// cutText reports whether an error's text says that a reply was cut off.
func cutText(msg string) bool { return strings.Contains(msg, agent.ErrReplyCut.Error()) }
