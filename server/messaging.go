package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/mcpkit/core"
)

// MaxMessagesPerHour is how many messages one session may send another in an
// hour.
const MaxMessagesPerHour = 20

// Errors SendMessage returns for a message it doesn't deliver.
var (
	// ErrMessageRate means the sender reached MaxMessagesPerHour.
	ErrMessageRate = fmt.Errorf("web: at most %d messages an hour from one session to another", MaxMessagesPerHour)
	// ErrMessageSelf means a session wrote to itself.
	ErrMessageSelf = errors.New("web: a session can't message itself")
)

// Names of the events the manager sends for tell_me_when_done, in
// host.SessionMessage.Event.
const (
	EventSessionFinished    = "session.finished"
	EventSessionNeedsAnswer = "session.needs_answer"
)

// messaging is the manager's record of who wrote to whom, and who waits for
// whom.
type messaging struct {
	mu   sync.Mutex
	sent map[[2]string][]time.Time
	// waits holds the sessions waiting for another to finish, as
	// {waiting, watched}.
	waits map[[2]string]bool
	now   func() time.Time
	stop  context.CancelFunc
	ctx   context.Context
}

// allow counts a message from one session to another, or refuses it.
func (g *messaging) allow(from, to string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	at, k := now(), [2]string{from, to}
	recent := slices.DeleteFunc(g.sent[k], func(t time.Time) bool { return at.Sub(t) >= time.Hour })
	if len(recent) >= MaxMessagesPerHour {
		g.sent[k] = recent
		return false
	}
	if g.sent == nil {
		g.sent = map[[2]string][]time.Time{}
	}
	g.sent[k] = append(recent, at)
	return true
}

// background is the context the waits run on. CloseAll ends it.
func (g *messaging) background() context.Context {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ctx == nil {
		g.ctx, g.stop = context.WithCancel(context.Background())
	}
	return g.ctx
}

func (g *messaging) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stop != nil {
		g.stop()
	}
	g.ctx, g.stop = nil, nil
}

// Peers returns the sessions that session id may message, newest first. On a
// server with no sign-in that is every other session. With sign-in it is the
// owner's others. A private session with no owner has none, since only its
// link lets anybody in.
func (m *SessionManager) Peers(ctx context.Context, id string) []SessionInfo {
	rid := resolve(id)
	me, ok := m.Info(ctx, rid)
	if !ok || (m.scoped && me.Owner == "") {
		return nil
	}
	return slices.DeleteFunc(m.Sessions(ctx), func(i SessionInfo) bool {
		return i.ID == rid || (m.scoped && i.Owner != me.Owner)
	})
}

// peer returns the session to, if from may message it. A session it may not
// message is ErrSessionNotFound, so the answer doesn't say that it exists.
func (m *SessionManager) peer(ctx context.Context, from, to string) (SessionInfo, error) {
	if resolve(from) == to {
		return SessionInfo{}, ErrMessageSelf
	}
	me, ok := m.Info(ctx, from)
	info, found := m.Info(ctx, to)
	if to == "" || !ok || !found || (m.scoped && (me.Owner == "" || me.Owner != info.Owner)) {
		return SessionInfo{}, ErrSessionNotFound
	}
	return info, nil
}

// refOf describes a session to the one it writes to.
func refOf(i SessionInfo) host.SessionRef {
	product := profileOf(i.ID)
	if product == "" {
		product = "chat"
	}
	return host.SessionRef{ID: i.ID, Title: i.Title, Product: product}
}

// SendMessage gives msg to session to, from session from, under Peers' rule
// and MaxMessagesPerHour. It fills in msg.From, and returns the message as
// delivered. A session that isn't loaded is loaded first. When SendMessage
// returns nil the message is stored (host.App.DeliverMessage).
func (m *SessionManager) SendMessage(ctx context.Context, from, to string, msg host.SessionMessage) (host.SessionMessage, error) {
	if _, err := m.peer(ctx, from, to); err != nil {
		return msg, err
	}
	me, _ := m.Info(ctx, from)
	msg.From = refOf(me)
	return m.deliver(ctx, resolve(from), to, msg)
}

// deliver counts msg against sender's rate and hands it to session to.
func (m *SessionManager) deliver(ctx context.Context, sender, to string, msg host.SessionMessage) (host.SessionMessage, error) {
	app, err := m.load(ctx, to)
	if err != nil {
		return msg, err
	}
	if !m.messaging.allow(sender, resolve(to)) {
		return msg, ErrMessageRate
	}
	out, err := app.DeliverMessage(ctx, msg)
	if err == nil {
		m.noteTurn(ctx, to, "")
	}
	return out, err
}

// TellWhenDone sends session from one message when session to finishes its
// turn, or when it needs an answer from its user. It returns at once. If to
// is already paused it returns that, and sends nothing. A second call before
// the message arrives changes nothing. The wait is in memory, so it ends if
// the server restarts, as the turn it waits for does.
func (m *SessionManager) TellWhenDone(ctx context.Context, from, to string) (pause host.Pause, now bool, err error) {
	if _, err := m.peer(ctx, from, to); err != nil {
		return host.Pause{}, false, err
	}
	app, err := m.load(ctx, to)
	if err != nil {
		return host.Pause{}, false, err
	}
	if app.Activity() != host.ActivityRunning {
		pause, err := app.AwaitPause(ctx)
		return pause, true, err
	}
	k := [2]string{resolve(from), to}
	bg := m.messaging.background()
	m.messaging.mu.Lock()
	defer m.messaging.mu.Unlock()
	if m.messaging.waits[k] {
		return host.Pause{}, false, nil
	}
	if m.messaging.waits == nil {
		m.messaging.waits = map[[2]string]bool{}
	}
	m.messaging.waits[k] = true
	go func() {
		pause, err := app.AwaitPause(bg)
		m.messaging.mu.Lock()
		delete(m.messaging.waits, k)
		m.messaging.mu.Unlock()
		if err != nil {
			return
		}
		info, ok := m.Info(bg, to)
		waiting, err := m.load(bg, k[0])
		if !ok || err != nil {
			return
		}
		// The session asked for this one, so it doesn't count as to's.
		if _, err := waiting.DeliverMessage(bg, pauseMessage(info, pause)); err == nil {
			m.noteTurn(bg, k[0], "")
		}
	}()
	return host.Pause{}, false, nil
}

// pauseRunes caps how much of a session's last answer goes to another.
const pauseRunes = 2000

func pauseMessage(info SessionInfo, pause host.Pause) host.SessionMessage {
	msg := host.SessionMessage{From: refOf(info), Event: EventSessionFinished, Text: pauseText(pause)}
	if pause.Activity == host.ActivityWaiting {
		msg.Event = EventSessionNeedsAnswer
	}
	msg.Data, _ = core.MarshalRawJSON(map[string]string{"session_id": info.ID, "ended": string(pause.Ended)})
	return msg
}

func pauseText(pause host.Pause) string {
	text := pause.Text
	if r := []rune(text); len(r) > pauseRunes {
		text = string(r[:pauseRunes]) + "…"
	}
	switch {
	case pause.Activity == host.ActivityWaiting:
		return "It is waiting for its user to answer: " + text
	case pause.Ended == host.HostTurnFailed:
		return "Its turn failed: " + text
	case pause.Ended == host.HostTurnCancelled:
		return "Its user cancelled the turn."
	case pause.Ended == "":
		return "It is idle."
	}
	return "It finished its turn. Its last reply: " + text
}

// Messaging is the extension that lets session id's model message the other
// sessions on this server: list_sessions, message_session and
// tell_me_when_done. A factory or a Profile's Build adds it with
// host.WithExtension, with SessionSpec.ID. Without it a session can still
// receive messages.
//
// message_session goes through the session's approval gate like any other
// tool that isn't read-only.
func (m *SessionManager) Messaging(id string) host.Extension {
	return &messagingExt{m: m, id: resolve(id)}
}

type messagingExt struct {
	host.BaseExtension
	m  *SessionManager
	id string
}

func (*messagingExt) Name() string { return "sessions" }

type listedSession struct {
	SessionID string   `json:"session_id"`
	Title     string   `json:"title,omitempty"`
	Product   string   `json:"product"`
	Sources   []string `json:"sources,omitempty"`
	Status    string   `json:"status"`
}

// maxListed caps list_sessions' answer. The newest come first.
const maxListed = 50

func (e *messagingExt) Tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	err := agent.AddFunc(src, "list_sessions",
		"List the other agent sessions you can message, newest first, with each one's status: idle, running, or waiting for its user.",
		func(ctx context.Context, _ struct{}) (string, error) {
			out := []listedSession{}
			for _, i := range e.m.Peers(ctx, e.id) {
				if len(out) == maxListed {
					break
				}
				l := listedSession{SessionID: i.ID, Title: i.Title, Product: refOf(i).Product, Status: string(i.Activity)}
				for _, s := range i.Sources {
					l.Sources = append(l.Sources, s.Name)
				}
				out = append(out, l)
			}
			b, err := json.Marshal(out)
			return string(b), err
		}, agent.ReadOnly())
	if err != nil {
		return nil, err
	}
	err = agent.AddFunc(src, "message_session",
		"Send a message to another agent session, such as that work it waits for is done. A running session reads it at its next step, and an idle one starts working on it. It sees that the message is from you and not from its user. You get no reply unless it writes back.",
		func(ctx context.Context, in struct {
			SessionID string `json:"session_id" jsonschema_description:"the session's id, from list_sessions"`
			Text      string `json:"text" jsonschema_description:"what to tell it, complete on its own, since it can't see this conversation"`
		}) (string, error) {
			if _, err := e.m.SendMessage(ctx, e.id, in.SessionID, host.SessionMessage{Text: in.Text}); err != nil {
				return "", explain(err, in.SessionID)
			}
			return "delivered", nil
		})
	if err != nil {
		return nil, err
	}
	err = agent.AddFunc(src, "tell_me_when_done",
		"Get one message when another session finishes its turn or needs an answer from its user. Don't check on it in the meantime: end your turn, and the message starts your next one.",
		func(ctx context.Context, in struct {
			SessionID string `json:"session_id" jsonschema_description:"the session's id, from list_sessions"`
		}) (string, error) {
			pause, now, err := e.m.TellWhenDone(ctx, e.id, in.SessionID)
			if err != nil {
				return "", explain(err, in.SessionID)
			}
			if now {
				return "It isn't running now, so no message will come. " + pauseText(pause), nil
			}
			return "You'll get a message when it finishes or needs an answer.", nil
		}, agent.ReadOnly())
	return src, err
}

// explain is err as the model should read it.
func explain(err error, id string) error {
	if errors.Is(err, ErrSessionNotFound) {
		return fmt.Errorf("no session %q that you can message; list_sessions has them", id)
	}
	return err
}

// MessageSession gives a session a message from a program. The caller must be
// able to open the session, as for Submit. MaxMessagesPerHour counts for each
// from_name.
func (s *HostService) MessageSession(ctx context.Context, req *connect.Request[webv1.MessageSessionRequest]) (*connect.Response[webv1.MessageSessionResponse], error) {
	in := req.Msg
	if _, err := s.appFor(ctx, in.GetSessionId()); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.GetFromName())
	if name == "" || len(name) > maxFromName {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("from_name says who is sending, in 1 to %d bytes", maxFromName))
	}
	msg := host.SessionMessage{From: host.SessionRef{Title: name}, Text: in.GetText(), Event: in.GetEvent()}
	if d := in.GetDataJson(); d != "" {
		if !json.Valid([]byte(d)) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("data_json is not JSON"))
		}
		msg.Data = core.NewRawJSON([]byte(d))
	}
	// A session id has no space, so a program's name can't use up a session's
	// rate.
	out, err := s.sessions.deliver(ctx, "program "+name, in.GetSessionId(), msg)
	switch {
	case errors.Is(err, ErrMessageRate):
		return nil, connect.NewError(connect.CodeResourceExhausted, err)
	case errors.Is(err, host.ErrMessageEmpty), errors.Is(err, host.ErrMessageTooLarge):
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	case err != nil:
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&webv1.MessageSessionResponse{MessageId: out.ID}), nil
}

// maxFromName caps MessageSessionRequest.from_name.
const maxFromName = 100
