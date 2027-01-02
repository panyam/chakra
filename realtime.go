package agent

import (
	"context"
	"time"

	"github.com/panyam/mcpkit/core"
)

// Realtime opens live voice sessions with a speech-to-speech model (#625).
//
// A Provider answers one request at a time. A speech-to-speech model keeps one
// two-way connection open for the whole call. Audio goes in all the time, and
// the model decides when to speak. So it has its own seam beside Provider.
// Runner.RunRealtime drives a session, with the same tools, middleware and
// policy gate as a turn.
type Realtime interface {
	// Open starts a session. ctx covers the whole session.
	Open(ctx context.Context, cfg RealtimeConfig) (RealtimeConn, error)
}

// RealtimeConfig is what the model knows from the start of a session.
type RealtimeConfig struct {
	// Instructions is the system prompt.
	Instructions string
	// Tools lists what the model may call. It is fixed for the session.
	Tools []core.ToolDef
}

// RealtimeConn is one open session.
//
// The implementation does what the vendor's server does for it. It finds where
// the caller starts and stops speaking, starts a reply when they stop, and
// cancels the running reply when they start.
//
// Recv is called from one goroutine, and the other methods from others at the
// same time. When the session ends, Recv returns why. An error from another
// method counts as a symptom of that.
type RealtimeConn interface {
	// AppendAudio sends the caller's next audio, in the format the
	// implementation was set up with. Silence has to be sent too, because the
	// server finds the end of speech by it.
	AppendAudio(audio []byte) error
	// SendToolResults adds RoleTool messages to the conversation. It doesn't
	// start a reply.
	SendToolResults(results []Message) error
	// RequestReply asks the model to speak, after tool results.
	RequestReply() error
	// Truncate tells the model that the caller heard only the first part of
	// a reply, so it forgets the rest.
	Truncate(itemID string, heard time.Duration) error
	// CancelReply stops the reply that the model is giving. Its
	// RealtimeReplyDone still comes. With no reply it does nothing.
	CancelReply() error
	// Recv waits for the next event. It returns io.EOF when the server ended
	// the session normally.
	Recv() (RealtimeEvent, error)
	// Close ends the session.
	Close() error
}

// RealtimeTool is how a tool behaves while people talk (#628). The zero value
// fits most tools. The call runs while the two talk, and the model speaks about
// the result at the next pause.
type RealtimeTool struct {
	// Result is when the model speaks about the result.
	Result ResultTiming
	// StopOnSpeech cancels a running call when the caller speaks, and tells
	// the model so. Set it on a search that is useless once they change their
	// mind. Any speech counts, "okay" included. Don't set it on a tool that
	// changes something, because that may be half done by then.
	StopOnSpeech bool
}

// ResultTiming is when the model speaks about a tool's result.
type ResultTiming string

const (
	// ResultWhenIdle waits until the model and the caller are done speaking.
	ResultWhenIdle ResultTiming = ""
	// ResultInterrupt cuts the model off, for news that can't wait. It never
	// cuts the caller off.
	ResultInterrupt ResultTiming = "interrupt"
	// ResultSilent says nothing about it. The model knows it from its next
	// reply on. When the caller has had no answer yet, the model still gives
	// one.
	ResultSilent ResultTiming = "silent"
)

// RealtimeEventKind says what a RealtimeEvent reports.
type RealtimeEventKind string

const (
	// RealtimeSpeechStarted means the caller began to speak.
	RealtimeSpeechStarted RealtimeEventKind = "speech-started"
	// RealtimeSpeechStopped means the caller finished a message, which
	// ItemID names. A RealtimeHeard for the same item follows, possibly after
	// the model's reply.
	RealtimeSpeechStopped RealtimeEventKind = "speech-stopped"
	// RealtimeHeard has the caller's words in Text. Error is set instead when
	// they couldn't be transcribed.
	RealtimeHeard RealtimeEventKind = "heard"
	// RealtimeReplyStarted means the model began a reply.
	RealtimeReplyStarted RealtimeEventKind = "reply-started"
	// RealtimeReplyAudio has the next piece of the reply's Audio. Pieces
	// usually arrive faster than they play.
	RealtimeReplyAudio RealtimeEventKind = "reply-audio"
	// RealtimeReplyText has the next piece of the reply's words in Text.
	RealtimeReplyText RealtimeEventKind = "reply-text"
	// RealtimeReplyDone ends a reply. It has the reply's ToolCalls and Usage.
	// Cancelled says that the caller interrupted it, and then ToolCalls is
	// empty. Error says that the model failed, and it ends the session.
	RealtimeReplyDone RealtimeEventKind = "reply-done"
	// RealtimeWarning is a complaint from the server that doesn't end the
	// session, in Error.
	RealtimeWarning RealtimeEventKind = "warning"
)

// RealtimeEvent is one thing that happened in a session.
type RealtimeEvent struct {
	Kind RealtimeEventKind `json:"kind"`
	// ItemID names the message the event is about.
	ItemID string `json:"itemId,omitempty"`
	Text   string `json:"text,omitempty"`
	Audio  []byte `json:"audio,omitempty"`
	// ToolCalls, Usage and Cancelled are for RealtimeReplyDone.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`
	Usage     *Usage     `json:"usage,omitempty"`
	Cancelled bool       `json:"cancelled,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// Speaker plays a session's replies to the caller. Only it knows how much has
// been played, because audio arrives faster than it plays.
type Speaker interface {
	// Play queues a piece of a reply. It must not wait for the audio to play.
	Play(itemID string, audio []byte)
	// Stop drops what hasn't played yet, because the caller began to speak.
	// It returns the replies that it cut, in the order they play. That is the
	// one on the line, and each one queued behind it, with nothing heard. A
	// reply that played to its end isn't in it.
	Stop() []Interruption
}

// RealtimeRequest is one call to RunRealtime.
type RealtimeRequest struct {
	// Audio is the caller's microphone. Keep sending while they are silent.
	// Closing it hangs up. Nothing reads it once RunRealtime returns, so a
	// sender also watches for that.
	Audio <-chan []byte
	// Speaker plays the replies. Required.
	Speaker Speaker
	// Emit receives the session as the events of ordinary turns. Nil is
	// allowed, and it is never called concurrently. Text arrives before it is
	// spoken, so a text-delta can have words that the caller never hears. The
	// message in turn-end is right.
	Emit func(Event)
	// Observe receives every RealtimeEvent in order, before the Runner acts
	// on it. Use it for live captions and timing. Nil is allowed. It must not
	// block.
	Observe func(RealtimeEvent)
	// SessionID names the session. The n-th message gets the ID
	// "<SessionID>.<n>". Empty leaves messages without ids.
	SessionID string
	// TranscriptWait is how long tool calls wait for the caller's words. Then
	// they run as if the caller had said nothing that could be made out. Zero
	// means 5 seconds.
	TranscriptWait time.Duration
}

// RealtimeResult is a finished session.
type RealtimeResult struct {
	// Messages is the conversation, the caller's messages included. A reply
	// that was cut off has only the words the caller heard, and Interrupted is
	// true. It is left out when they heard none of it (#626). The cut is an
	// estimate, and can be a few words off.
	Messages []Message `json:"messages"`
	// Usage sums the tokens of every reply.
	Usage Usage `json:"usage"`
	// Interruptions lists each reply the caller cut off by speaking.
	Interruptions []Interruption `json:"interruptions,omitempty"`
}

// Interruption is a reply that was cut off.
type Interruption struct {
	// ItemID names the reply.
	ItemID string `json:"itemId"`
	// Heard is how much of its audio had played.
	Heard time.Duration `json:"heard"`
	// Length is how much of its audio there was, played or not. Heard and
	// Length together say which words the caller heard.
	Length time.Duration `json:"length"`
}
