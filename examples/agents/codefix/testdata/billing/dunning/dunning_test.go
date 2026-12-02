package dunning

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func dates(ts []time.Time) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Format("Mon 2006-01-02 15:04")
	}
	return out
}

func TestDefaultRetries(t *testing.T) {
	failed := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC) // a Monday
	got := dates(Default.Retries(failed, time.UTC))
	want := []string{"Tue 2026-03-03 10:00", "Thu 2026-03-05 10:00", "Mon 2026-03-09 10:00", "Tue 2026-03-10 10:00"}
	if len(got) != len(want) {
		t.Fatalf("Retries = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("retry %d = %s, want %s", i+1, got[i], want[i])
		}
	}
}

func TestRetriesSkipWeekendsInCustomerZone(t *testing.T) {
	sydney, _ := time.LoadLocation("Australia/Sydney")
	failed := time.Date(2026, 3, 5, 8, 0, 0, 0, sydney) // a Thursday morning
	p := Policy{Offsets: []int{9, 2}, SkipWeekends: true}
	for _, r := range p.Retries(failed, sydney) {
		if wd := r.In(sydney).Weekday(); wd == time.Saturday || wd == time.Sunday {
			t.Errorf("a retry falls on %s in Sydney: %s", wd, r.In(sydney).Format(time.DateTime))
		}
	}
}

func TestOffsetsInAnyOrder(t *testing.T) {
	failed := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	got := Policy{Offsets: []int{7, 1}}.Retries(failed, time.UTC)
	if len(got) != 2 || got[0].Day() != 3 || got[1].Day() != 9 {
		t.Errorf("Retries = %v", dates(got))
	}
}

// MaxAttempts counts the payment that failed as the first attempt, so a
// cap of three leaves two retries.
func TestMaxAttemptsCountsTheFirstTry(t *testing.T) {
	failed := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	p := Policy{Offsets: []int{1, 2, 3, 4}, MaxAttempts: 3}
	if got := p.Retries(failed, time.UTC); len(got) != 2 {
		t.Errorf("MaxAttempts 3 gave %d retries, want 2: %v", len(got), dates(got))
	}
}

func TestNotices(t *testing.T) {
	failed := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	ns := Policy{Offsets: []int{2, 4}}.Notices(failed, time.UTC)
	want := []string{"payment-failed", "retry-1", "final-notice"}
	if len(ns) != len(want) {
		t.Fatalf("Notices = %v", ns)
	}
	for i, n := range ns {
		if n.Template != want[i] {
			t.Errorf("notice %d = %s, want %s", i, n.Template, want[i])
		}
	}
	if !ns[2].At.Equal(time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("final notice at %s", ns[2].At)
	}
}

func TestSuspend(t *testing.T) {
	failed := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	p := Policy{Offsets: []int{2}}
	if p.Suspend(failed, time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC), time.UTC) {
		t.Error("suspended before the last retry cleared")
	}
	if !p.Suspend(failed, time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC), time.UTC) {
		t.Error("not suspended a day after the last retry")
	}
}
