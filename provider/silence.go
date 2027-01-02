package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
)

// DefaultIdleTimeout is how long a provider waits for the next byte of a reply
// when its config sets no HTTPClient (#796). The longest quiet stretch in about
// 8,000 saved calls was 47 seconds. A call that doesn't stream can be quiet
// until its whole answer is ready, so the limit is well above that.
const DefaultIdleTimeout = 10 * time.Minute

// IdleTimeoutClient returns a copy of base that gives up on a request when the
// server sends nothing for limit. Each byte starts the wait again, so a long
// reply that keeps arriving is never cut off, unlike with http.Client.Timeout.
// A keep-alive comment counts as a byte. Time the caller spends between two
// reads doesn't count.
//
// The error wraps agent.ErrReplySilent. It comes from the request when no
// headers arrived, and from reading the body after that.
//
// A nil base means http.DefaultClient. A limit of zero means
// DefaultIdleTimeout, and a negative one returns base as it is.
func IdleTimeoutClient(base *http.Client, limit time.Duration) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	if limit < 0 {
		return base
	}
	if limit == 0 {
		limit = DefaultIdleTimeout
	}
	c := *base
	next := base.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = &idleTransport{next: next, limit: limit}
	return &c
}

type idleTransport struct {
	next  http.RoundTripper
	limit time.Duration
}

func (t *idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	timer := time.AfterFunc(t.limit, func() {
		cancel(fmt.Errorf("%w for %s", agent.ErrReplySilent, t.limit))
	})
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	timer.Stop()
	if err != nil {
		err = silence(ctx, err)
		cancel(nil)
		return nil, err
	}
	resp.Body = &idleBody{body: resp.Body, ctx: ctx, cancel: cancel, timer: timer, limit: t.limit}
	return resp, nil
}

// silence returns why ctx gave up when that was the idle limit, and err
// otherwise.
func silence(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, agent.ErrReplySilent) {
		return cause
	}
	return err
}

// idleBody runs the timer only while a Read waits.
type idleBody struct {
	body   io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	limit  time.Duration
	once   sync.Once
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.limit)
	n, err := b.body.Read(p)
	b.timer.Stop()
	if err != nil && err != io.EOF {
		err = silence(b.ctx, err)
	}
	return n, err
}

func (b *idleBody) Close() error {
	err := b.body.Close()
	b.once.Do(func() {
		b.timer.Stop()
		b.cancel(nil)
	})
	return err
}

// silentText reports whether an error's text says that a reply went silent.
func silentText(msg string) bool { return strings.Contains(msg, agent.ErrReplySilent.Error()) }
