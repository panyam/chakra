// Package calendar works with billing periods and dates in a customer's time
// zone: month lengths, monthly periods from an anchor day, and business
// days.
package calendar

import (
	"fmt"
	"time"
)

// Period is a span of time from Start up to End. Billing periods meet end to
// start, so a moment belongs to exactly one of them.
type Period struct {
	Start, End time.Time
}

// Contains reports whether t falls in p.
func (p Period) Contains(t time.Time) bool {
	return !t.Before(p.Start) && t.Before(p.End)
}

// Days counts the calendar days in p, by date in Start's location.
func (p Period) Days() int {
	return int(dayNumber(p.End.In(p.Start.Location())) - dayNumber(p.Start))
}

// String writes p as its first and last dates, such as
// "2026-03-01 – 2026-03-31".
func (p Period) String() string {
	last := p.End.In(p.Start.Location()).AddDate(0, 0, -1)
	return p.Start.Format(time.DateOnly) + " – " + last.Format(time.DateOnly)
}

// dayNumber counts days from the Unix epoch to t's date, read in t's own
// location.
func dayNumber(t time.Time) int64 {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

// DaysBetween returns how many whole 24-hour spans fit between a and b.
//
// Deprecated: billctl's ageing report uses it and has always counted elapsed
// time. Billing counts dates; use Period.Days.
func DaysBetween(a, b time.Time) int {
	return int(b.Sub(a) / (24 * time.Hour))
}

// DaysIn returns how many days month m of year y has.
func DaysIn(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// AddMonths moves t by n months, keeping its clock time and location. A day
// that the target month doesn't have becomes the month's last day.
func AddMonths(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	target := time.Date(y, m+time.Month(n), 1, 0, 0, 0, 0, t.Location())
	if last := DaysIn(target.Year(), target.Month()); d > last {
		d = last
	}
	return time.Date(target.Year(), target.Month(), d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
}

// Monthly returns the nth monthly period counted from anchor. Period 0
// starts at anchor. Each period starts on anchor's day of the month, or on
// the month's last day when the month is shorter.
func Monthly(anchor time.Time, n int) Period {
	return Period{Start: AddMonths(anchor, n), End: AddMonths(anchor, n+1)}
}

// PeriodAt returns the monthly period from anchor that contains t, and its
// number. A t before anchor is an error.
func PeriodAt(anchor, t time.Time) (Period, int, error) {
	if t.Before(anchor) {
		return Period{}, 0, fmt.Errorf("calendar: %s is before the anchor %s", t, anchor)
	}
	ay, am, _ := anchor.Date()
	ty, tm, _ := t.In(anchor.Location()).Date()
	n := (ty-ay)*12 + int(tm-am)
	for n > 0 && Monthly(anchor, n).Start.After(t) {
		n--
	}
	for !Monthly(anchor, n).Contains(t) {
		n++
	}
	return Monthly(anchor, n), n, nil
}

// StartOfDay returns midnight at the start of t's date in loc.
func StartOfDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// NextBusinessDay returns t in loc if that is a weekday, and otherwise the
// Monday after, at the same clock time.
func NextBusinessDay(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, 2)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	}
	return t
}

// Date is a calendar date with no time zone, such as the last day a coupon
// can be used.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// DateOf returns t's date in loc.
func DateOf(t time.Time, loc *time.Location) Date {
	y, m, d := t.In(loc).Date()
	return Date{y, m, d}
}

// ParseDate reads a date written as 2006-01-02.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, fmt.Errorf("calendar: %w", err)
	}
	return DateOf(t, time.UTC), nil
}

// IsZero reports whether d is the zero Date.
func (d Date) IsZero() bool { return d == Date{} }

// Before reports whether d comes before e.
func (d Date) Before(e Date) bool {
	if d.Year != e.Year {
		return d.Year < e.Year
	}
	if d.Month != e.Month {
		return d.Month < e.Month
	}
	return d.Day < e.Day
}

// After reports whether d comes after e.
func (d Date) After(e Date) bool { return e.Before(d) }

// String writes d as 2006-01-02.
func (d Date) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}
