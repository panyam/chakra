package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	agent "github.com/panyam/chakra"
)

// Transient HTTP failures from a model endpoint are retried before they
// become a turn error. Examples are a 429 from a tokens-per-minute limit, or a
// server that is overloaded or briefly unavailable. The endpoint usually says
// how long to wait, and every vendor's own client waits that long. So a turn
// doesn't end over a five-second limit window (#203).
const (
	// maxSendAttempts bounds one request to the first try plus five retries.
	maxSendAttempts = 6
	// maxRetryWait caps a single wait, whatever the endpoint asks for.
	maxRetryWait = 60 * time.Second
)

// retrySleep waits d or until ctx ends. Tests replace it.
var retrySleep = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sendWithRetry calls newReq for a fresh request on each attempt, so the body
// can be read again, and sends it. A 2xx response is returned open for the
// caller to read. The retryable statuses are 429 (other than an exhausted
// quota), 500, 502, 503, 504 and 529. sendWithRetry retries them after the
// wait that the endpoint asks for. If the endpoint doesn't say, it uses an
// exponential backoff. Any other status, and the status on the last attempt,
// comes back as a *ProviderError. A transport error is not retried, since
// the request may have reached the server. The one exception is a closed idle
// connection, which sendWithRetry retries at once (#449). A transport error
// that comes back says which connection the request went out on, such as
// "(reused connection, idle 4.98s)" or "(new connection)", and wraps the
// original error. A plain EOF on a connection that sat idle near the server's
// keep-alive limit points at a different cause than one on a fresh
// connection (#537).
func sendWithRetry(ctx context.Context, client *http.Client, newReq func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		var conn *httptrace.GotConnInfo
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) { conn = &info },
		}))
		resp, err := client.Do(req)
		if err != nil {
			if attempt < maxSendAttempts && closedIdle(err) {
				continue
			}
			if cause := silentCause(err); cause != nil {
				return nil, cause
			}
			return nil, fmt.Errorf("%w %s", err, connNote(conn))
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		perr := &ProviderError{StatusCode: resp.StatusCode, Body: string(msg)}
		if attempt >= maxSendAttempts || !retryable(resp.StatusCode, perr.Body) {
			return nil, perr
		}
		if err := retrySleep(ctx, retryWait(resp.Header, perr.Body, attempt)); err != nil {
			return nil, perr
		}
	}
}

// closedIdle reports whether err is Go's "server closed idle connection".
// The transport raises it when it read EOF on a kept-alive connection with
// no request waiting on it. So the server closed the connection before it
// took this request, and the model never ran it. Go resends such a request
// itself only when it counts it as idempotent, and never resends a POST. A
// local llama-server closes idle connections often enough to fail cases at
// random. The error is unexported, so closedIdle matches its text.
func closedIdle(err error) bool {
	var uerr *url.Error
	return errors.As(err, &uerr) && uerr.Err != nil && uerr.Err.Error() == "http: server closed idle connection"
}

// transportNote matches what connNote writes.
var transportNote = regexp.MustCompile(`\((reused connection, idle [^)]*|new connection|no connection)\)`)

// TransportErrorText reports whether an error's text holds the connection
// note that this package's providers add to a transport error, such as a
// plain EOF or a reset, or that it says a reply went silent (#796) or was cut
// off (#806). An eval report that keeps only a turn's error as
// text uses it to tell a run lost to the transport from a run the model got
// wrong (#537). A status error, such as a 429 or a 500, has no note.
func TransportErrorText(msg string) bool {
	return transportNote.MatchString(msg) || silentText(msg) || cutText(msg)
}

// silentCause returns the silence under a request error, without the url that
// http.Client adds, or nil when err is something else.
func silentCause(err error) error {
	var uerr *url.Error
	if errors.Is(err, agent.ErrReplySilent) && errors.As(err, &uerr) {
		return uerr.Err
	}
	return nil
}

// connNote describes the connection a failed request went out on.
func connNote(conn *httptrace.GotConnInfo) string {
	switch {
	case conn == nil:
		return "(no connection)"
	case conn.Reused:
		return fmt.Sprintf("(reused connection, idle %s)", conn.IdleTime.Round(time.Millisecond))
	default:
		return "(new connection)"
	}
}

func retryable(status int, body string) bool {
	switch status {
	case http.StatusTooManyRequests:
		// An exhausted quota or billing limit won't clear by waiting.
		return !strings.Contains(body, "insufficient_quota")
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return true
	}
	return false
}

// tryAgainIn matches the wait OpenAI writes into a rate-limit message, such
// as "Please try again in 5.482s" or "in 820ms".
var tryAgainIn = regexp.MustCompile(`(?i)try again in ([0-9.]+)\s*(ms|s)\b`)

// retryDelay matches the wait Google writes into a 429's RetryInfo detail,
// such as "retryDelay": "17s" or "0.5s".
var retryDelay = regexp.MustCompile(`"retryDelay"\s*:\s*"([0-9.]+)s"`)

// retryWait returns how long to wait before attempt+1. It checks the
// Retry-After or retry-after-ms header first, then a wait named in the body:
// OpenAI's "try again in" or Google's retryDelay.
// Otherwise it backs off 1s, 2s, 4s and so on. Every wait is capped at
// maxRetryWait.
func retryWait(h http.Header, body string, attempt int) time.Duration {
	wait := time.Duration(0)
	if ms, err := strconv.ParseFloat(h.Get("retry-after-ms"), 64); err == nil && ms > 0 {
		wait = time.Duration(ms * float64(time.Millisecond))
	} else if v := h.Get("Retry-After"); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil {
			wait = time.Duration(secs * float64(time.Second))
		} else if at, err := http.ParseTime(v); err == nil {
			wait = time.Until(at)
		}
	} else if m := tryAgainIn.FindStringSubmatch(body); m != nil {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			unit := time.Second
			if strings.EqualFold(m[2], "ms") {
				unit = time.Millisecond
			}
			wait = time.Duration(n * float64(unit))
		}
	} else if m := retryDelay.FindStringSubmatch(body); m != nil {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			wait = time.Duration(n * float64(time.Second))
		}
	}
	if wait <= 0 {
		wait = time.Second << (attempt - 1)
	}
	if wait > maxRetryWait {
		wait = maxRetryWait
	}
	return wait
}
