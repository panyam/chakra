package calendar

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestContains(t *testing.T) {
	p := Period{day(2026, 3, 1), day(2026, 4, 1)}
	if !p.Contains(day(2026, 3, 1)) {
		t.Error("a period contains its start")
	}
	if !p.Contains(day(2026, 3, 31).Add(23 * time.Hour)) {
		t.Error("a period contains its last evening")
	}
	if p.Contains(day(2026, 2, 28)) {
		t.Error("a period doesn't contain the day before it")
	}
}

func TestDays(t *testing.T) {
	cases := []struct {
		p    Period
		want int
	}{
		{Period{day(2026, 2, 1), day(2026, 3, 1)}, 28},
		{Period{day(2028, 2, 1), day(2028, 3, 1)}, 29},
		{Period{day(2026, 1, 15), day(2026, 2, 15)}, 31},
		{Period{day(2026, 6, 10), day(2026, 6, 10)}, 0},
	}
	for _, c := range cases {
		if got := c.p.Days(); got != c.want {
			t.Errorf("%v has %d days, want %d", c.p, got, c.want)
		}
	}
}

// billctl's ageing report has always counted 24-hour spans, so a March in
// New York, which loses an hour, is 30 of them.
func TestDaysBetweenCountsElapsedTime(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	a := time.Date(2026, 3, 1, 0, 0, 0, 0, ny)
	b := time.Date(2026, 4, 1, 0, 0, 0, 0, ny)
	if got := DaysBetween(a, b); got != 30 {
		t.Errorf("DaysBetween over a New York March = %d, want 30", got)
	}
}

func TestDaysIn(t *testing.T) {
	if DaysIn(2026, time.February) != 28 || DaysIn(2028, time.February) != 29 || DaysIn(2026, time.April) != 30 {
		t.Error("DaysIn is wrong")
	}
}

func TestAddMonths(t *testing.T) {
	cases := []struct {
		from time.Time
		n    int
		want time.Time
	}{
		{day(2026, 1, 15), 1, day(2026, 2, 15)},
		{day(2026, 1, 31), 1, day(2026, 2, 28)},
		{day(2028, 1, 31), 1, day(2028, 2, 29)},
		{day(2026, 1, 31), 2, day(2026, 3, 31)},
		{day(2026, 11, 30), 3, day(2027, 2, 28)},
		{day(2026, 5, 31), -1, day(2026, 4, 30)},
	}
	for _, c := range cases {
		if got := AddMonths(c.from, c.n); !got.Equal(c.want) {
			t.Errorf("AddMonths(%s, %d) = %s, want %s", c.from.Format(time.DateOnly), c.n, got.Format(time.DateOnly), c.want.Format(time.DateOnly))
		}
	}
}

func TestMonthlyKeepsTheAnchorDay(t *testing.T) {
	anchor := day(2026, 1, 31)
	want := []time.Time{day(2026, 1, 31), day(2026, 2, 28), day(2026, 3, 31), day(2026, 4, 30)}
	for n, w := range want {
		if got := Monthly(anchor, n).Start; !got.Equal(w) {
			t.Errorf("period %d starts %s, want %s", n, got.Format(time.DateOnly), w.Format(time.DateOnly))
		}
	}
}

func TestPeriodAt(t *testing.T) {
	anchor := day(2026, 1, 10)
	p, n, err := PeriodAt(anchor, day(2026, 3, 9))
	if err != nil || n != 1 || !p.Start.Equal(day(2026, 2, 10)) {
		t.Errorf("PeriodAt = %v, %d, %v", p, n, err)
	}
	p, n, _ = PeriodAt(anchor, day(2026, 3, 10))
	if n != 2 || !p.Start.Equal(day(2026, 3, 10)) {
		t.Errorf("PeriodAt on the anchor day = %v, %d", p, n)
	}
	if _, _, err := PeriodAt(anchor, day(2025, 12, 1)); err == nil {
		t.Error("a time before the anchor should fail")
	}
}

func TestNextBusinessDay(t *testing.T) {
	fri := time.Date(2026, 3, 6, 9, 0, 0, 0, time.UTC)
	if got := NextBusinessDay(fri, time.UTC); !got.Equal(fri) {
		t.Errorf("a Friday moved to %s", got)
	}
	sat := fri.AddDate(0, 0, 1)
	if got := NextBusinessDay(sat, time.UTC); got.Weekday() != time.Monday || got.Day() != 9 {
		t.Errorf("a Saturday moved to %s", got)
	}
}

func TestDate(t *testing.T) {
	d, err := ParseDate("2026-03-31")
	if err != nil || d != (Date{2026, time.March, 31}) {
		t.Fatalf("ParseDate = %v, %v", d, err)
	}
	if !d.Before(Date{2026, time.April, 1}) || d.After(Date{2026, time.April, 1}) || d.Before(d) {
		t.Error("Date ordering is wrong")
	}
	if d.String() != "2026-03-31" || !(Date{}).IsZero() {
		t.Error("Date String or IsZero is wrong")
	}
	tokyo := time.FixedZone("JST", 9*3600)
	if got := DateOf(time.Date(2026, 3, 31, 20, 0, 0, 0, time.UTC), tokyo); got != (Date{2026, time.April, 1}) {
		t.Errorf("DateOf in Tokyo = %v", got)
	}
}
