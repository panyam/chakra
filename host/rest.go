package host

import (
	"context"
	"errors"
)

// Rest says how a session came to need nothing more from its agent.
type Rest struct {
	// Activity is ActivityIdle after a turn ended, or ActivityWaiting when
	// the session asked its user something.
	Activity Activity
	// Ended is how the last turn ended: HostTurnDone, HostTurnFailed or
	// HostTurnCancelled. It is empty when no turn has ended, and when the
	// session is waiting.
	Ended HostEventKind
	// Text is the last turn's answer, or its error, or the question the
	// session is waiting on.
	Text string
}

// AwaitRest returns once no turn is running, or the session waits for its
// user's answer. It returns at once if that is already so. It is for telling
// somebody else that this session finished, with no polling. It returns ctx's
// error if ctx ends first, and an error once the App is closed.
func (a *App) AwaitRest(ctx context.Context) (Rest, error) {
	sub := a.events.log.Subscribe()
	defer sub.Close()
	var (
		off     int
		running bool
		last    = Rest{Activity: ActivityIdle}
		asks    = map[int64]string{}
		newest  int64
	)
	for {
		evs, next := a.events.log.ReadFrom(off)
		start := next - len(evs)
		for i, ev := range evs {
			stampAskID(&ev, start+i)
			switch ev.Kind {
			case HostUserInput, HostTriggerFired:
				running = true
			case HostTurnDone, HostTurnFailed, HostTurnCancelled:
				running = false
				last = Rest{Activity: ActivityIdle, Ended: ev.Kind, Text: ev.Err}
				if ev.Result != nil {
					last.Text = ev.Result.Text
				}
			case HostElicitRequest:
				newest = ev.AskID
				asks[newest] = ""
				if ev.Elicit != nil {
					asks[newest] = ev.Elicit.Message
				}
			case HostElicitResolved:
				delete(asks, ev.AskID)
			}
		}
		off = next
		if len(asks) > 0 {
			return Rest{Activity: ActivityWaiting, Text: asks[newest]}, nil
		}
		if !running {
			return last, nil
		}
		select {
		case <-sub.Notify():
		case <-ctx.Done():
			return Rest{}, ctx.Err()
		case <-a.streams.ctx.Done():
			return Rest{}, errors.New("host: AwaitRest on a closed App")
		}
	}
}
