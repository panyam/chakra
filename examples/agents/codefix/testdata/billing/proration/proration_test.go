package proration

import (
	"testing"
	"time"
	_ "time/tzdata"

	"example.com/billing/calendar"
)

var march = calendar.Period{
	Start: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	End:   time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
}

func TestLeft(t *testing.T) {
	cases := []struct {
		at   time.Time
		want Fraction
	}{
		{time.Date(2026, 3, 16, 15, 0, 0, 0, time.UTC), Fraction{16, 31}},
		{time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), Fraction{31, 31}},
		{time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Fraction{31, 31}},
		{time.Date(2026, 3, 31, 23, 0, 0, 0, time.UTC), Fraction{1, 31}},
		{time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), Fraction{0, 31}},
	}
	for _, c := range cases {
		if got := Left(march, c.at); got != c.want {
			t.Errorf("Left at %s = %v, want %v", c.at.Format(time.DateTime), got, c.want)
		}
	}
}

func TestUsed(t *testing.T) {
	if got := Used(march, time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)); got != (Fraction{15, 31}) {
		t.Errorf("Used = %v, want 15/31", got)
	}
}

func TestOf(t *testing.T) {
	if got := (Fraction{1, 2}).Of(999); got != 500 {
		t.Errorf("half of 9.99 = %d, want 500", got)
	}
	if got := (Fraction{}).Of(999); got != 0 {
		t.Errorf("an empty fraction = %d", got)
	}
}

func TestUpgradeCharge(t *testing.T) {
	c := Change{Period: march, At: time.Date(2026, 3, 16, 9, 0, 0, 0, time.UTC), OldPrice: 2999, NewPrice: 4999}
	if got := c.Charge(); got != 2580 {
		t.Errorf("charge = %d, want 2580", got)
	}
}

// A downgrade on March 16 gives back 16/31 of the old price, rounded to the
// nearest cent like the charge is.
func TestDowngradeCredit(t *testing.T) {
	c := Change{Period: march, At: time.Date(2026, 3, 16, 9, 0, 0, 0, time.UTC), OldPrice: 2999, NewPrice: 1999}
	if got := c.Credit(); got != -1548 {
		t.Errorf("credit = %d, want -1548", got)
	}
	if got := c.Net(); got != -516 {
		t.Errorf("net = %d, want -516", got)
	}
}

func nyMarch(t *testing.T) calendar.Period {
	t.Helper()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return calendar.Period{Start: time.Date(2026, 3, 1, 0, 0, 0, 0, ny), End: time.Date(2026, 4, 1, 0, 0, 0, 0, ny)}
}

// New York's clocks go forward on March 8, and a day is still a day: a
// start on March 5 leaves 27 of March's 31 days.
func TestLeftAcrossClockChange(t *testing.T) {
	p := nyMarch(t)
	at := time.Date(2026, 3, 5, 15, 0, 0, 0, p.Start.Location())
	if got := Left(p, at); got != (Fraction{27, 31}) {
		t.Errorf("Left from March 5 in New York = %v, want 27/31", got)
	}
}

// The day a start falls on is read in the period's time zone, whatever
// zone the start time is written in: 01:00 UTC on March 20 is 9 pm on
// March 19 in New York.
func TestLeftUsesThePeriodsZone(t *testing.T) {
	p := nyMarch(t)
	at := time.Date(2026, 3, 20, 1, 0, 0, 0, time.UTC)
	if got := Left(p, at); got != (Fraction{13, 31}) {
		t.Errorf("Left from 2026-03-20T01:00Z in New York = %v, want 13/31", got)
	}
}
