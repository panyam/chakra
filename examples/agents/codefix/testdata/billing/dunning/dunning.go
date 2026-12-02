// Package dunning plans what happens after a payment fails: when to retry
// the card, and when to email the customer about it.
package dunning

import (
	"fmt"
	"slices"
	"time"
)

// Policy says when to retry a failed payment.
type Policy struct {
	// Offsets are the days after the failure on which to retry, counted in
	// the customer's time zone. Their order doesn't matter.
	Offsets []int
	// MaxAttempts caps how many retries are made. Zero means one retry for
	// each offset.
	MaxAttempts int
	// SkipWeekends moves a retry that falls on a Saturday or a Sunday to the
	// Monday after.
	SkipWeekends bool
}

// Default retries 1, 3, 5 and 8 days after a failure, on weekdays.
var Default = Policy{Offsets: []int{1, 3, 5, 8}, MaxAttempts: 5, SkipWeekends: true}

// Retries returns when to retry a payment that failed at failed, for a
// customer in loc, earliest first.
func (p Policy) Retries(failed time.Time, loc *time.Location) []time.Time {
	offsets := slices.Sorted(slices.Values(p.Offsets))
	n := len(offsets)
	if p.MaxAttempts > 0 {
		n = min(n, p.MaxAttempts-1)
	}
	local := failed.In(loc)
	out := make([]time.Time, 0, n)
	for _, d := range offsets[:n] {
		t := local.AddDate(0, 0, d)
		if p.SkipWeekends {
			t = skipWeekend(t)
		}
		if len(out) > 0 && !t.After(out[len(out)-1]) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// skipWeekend moves t off a weekend to the Monday after, at the same clock
// time.
func skipWeekend(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, 2)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	}
	return t
}

// Notice is an email to the customer about a failed payment.
type Notice struct {
	At       time.Time
	Template string
}

// Notices plans the emails for a payment that failed at failed: one at
// once, one before each retry but the last, and a final one with the last
// retry saying the account will be suspended if it fails too.
func (p Policy) Notices(failed time.Time, loc *time.Location) []Notice {
	retries := p.Retries(failed, loc)
	out := []Notice{{At: failed.In(loc), Template: "payment-failed"}}
	for i, r := range retries {
		tmpl := fmt.Sprintf("retry-%d", i+1)
		if i == len(retries)-1 {
			tmpl = "final-notice"
		}
		out = append(out, Notice{At: r.Add(-24 * time.Hour), Template: tmpl})
	}
	return out
}

// Suspend reports whether an account whose payment first failed at failed
// should be suspended at now: after the last retry has had a day to clear.
func (p Policy) Suspend(failed, now time.Time, loc *time.Location) bool {
	retries := p.Retries(failed, loc)
	if len(retries) == 0 {
		return !now.Before(failed.Add(24 * time.Hour))
	}
	return !now.Before(retries[len(retries)-1].Add(24 * time.Hour))
}
