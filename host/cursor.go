package host

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrCursorExpired is SubscribeFrom's answer to a cursor the session can no
// longer resume from: one from another run, one past every event the
// session has, or one whose events the RunStore no longer holds. The caller
// falls back to a full replay (Subscribe, or SubscribeFrom with "").
var ErrCursorExpired = errors.New("host: event cursor expired")

// cursor is a HostEvent's position in its run's event log (HostEvent.Cursor).
//
// A persisted event is "<seq>:<run>". seq counts the run's stored events
// from 1, so it is the event's position in LoadRun's Events, and a replay
// from the RunStore gives the event the same cursor after a restart. An
// ephemeral event is "<seq>.<epoch>.<k>:<run>", the k-th event after stored
// event seq. epoch changes when the process starts or the session switches
// runs. Ephemeral events are gone after a restart, so a cursor from another
// epoch resumes after stored event seq. The run comes last, so a run id may
// contain colons.
//
// An event emitted before the session's first run has an empty run, such as
// the user input of a new session's first turn. Its seq still counts from
// the start of the run the turn creates, so it resolves against the
// session's current run.
type cursor struct {
	run   string
	seq   int
	epoch string
	k     int
}

func (c cursor) String() string {
	if c.k == 0 {
		return strconv.Itoa(c.seq) + ":" + c.run
	}
	return strconv.Itoa(c.seq) + "." + c.epoch + "." + strconv.Itoa(c.k) + ":" + c.run
}

// parseCursor reads a cursor that String wrote.
func parseCursor(s string) (cursor, error) {
	pos, run, ok := strings.Cut(s, ":")
	bad := fmt.Errorf("%w: malformed cursor %q", ErrCursorExpired, s)
	if !ok {
		return cursor{}, bad
	}
	c := cursor{run: run}
	fields := strings.Split(pos, ".")
	var err error
	if c.seq, err = strconv.Atoi(fields[0]); err != nil || c.seq < 0 {
		return cursor{}, bad
	}
	switch len(fields) {
	case 1:
		return c, nil
	case 3:
		c.epoch = fields[1]
		if c.k, err = strconv.Atoi(fields[2]); err != nil || c.k <= 0 || c.epoch == "" {
			return cursor{}, bad
		}
		return c, nil
	}
	return cursor{}, bad
}

// after reports whether c comes after d in one epoch of one run. A stored
// event comes before the ephemeral events that follow it.
func (c cursor) after(d cursor) bool {
	if c.seq != d.seq {
		return c.seq > d.seq
	}
	return c.k > d.k
}

// newEpoch mints the epoch for the ephemeral cursors of one process run of
// one session run.
func newEpoch() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
