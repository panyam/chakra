package metering

import (
	"slices"
	"testing"
	"time"

	"example.com/billing/calendar"
)

var march = calendar.Period{
	Start: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	End:   time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
}

func at(d, h int) time.Time { return time.Date(2026, 3, d, h, 0, 0, 0, time.UTC) }

func TestRecordDropsRetries(t *testing.T) {
	var s Store
	e := Event{ID: "e1", Customer: "acme", Meter: "api", Qty: 5, At: at(2, 0)}
	if !s.Record(e) {
		t.Fatal("the first event wasn't added")
	}
	if s.Record(e) {
		t.Error("a retried event was added twice")
	}
	if s.Len() != 1 {
		t.Errorf("Len = %d, want 1", s.Len())
	}
}

func TestUsage(t *testing.T) {
	s := NewStore()
	for i, q := range []int64{5, 12, 7} {
		s.Record(Event{ID: string(rune('a' + i)), Customer: "acme", Meter: "api", Qty: q, At: at(i+1, 9)})
	}
	s.Record(Event{ID: "x", Customer: "globex", Meter: "api", Qty: 100, At: at(3, 9)})
	s.Record(Event{ID: "y", Customer: "acme", Meter: "storage", Qty: 100, At: at(3, 9)})
	s.Record(Event{ID: "z", Customer: "acme", Meter: "api", Qty: 100, At: time.Date(2026, 2, 28, 23, 0, 0, 0, time.UTC)})
	if got := s.Usage("acme", "api", Sum, march); got != 24 {
		t.Errorf("sum = %d, want 24", got)
	}
	if got := s.Usage("acme", "api", Max, march); got != 12 {
		t.Errorf("max = %d, want 12", got)
	}
	if got := s.Usage("acme", "api", Last, march); got != 7 {
		t.Errorf("last = %d, want 7", got)
	}
	if got := s.Usage("nobody", "api", Sum, march); got != 0 {
		t.Errorf("no events = %d, want 0", got)
	}
}

// Last goes by the event's time, not the order the events arrived in.
func TestLastIsByTime(t *testing.T) {
	var s Store
	s.Record(Event{ID: "late", Customer: "acme", Meter: "gb", Qty: 40, At: at(20, 0)})
	s.Record(Event{ID: "early", Customer: "acme", Meter: "gb", Qty: 10, At: at(5, 0)})
	if got := s.Usage("acme", "gb", Last, march); got != 40 {
		t.Errorf("last = %d, want 40", got)
	}
}

func TestEventsAndMeters(t *testing.T) {
	var s Store
	s.Record(Event{ID: "2", Customer: "acme", Meter: "gb", Qty: 1, At: at(9, 0)})
	s.Record(Event{ID: "1", Customer: "acme", Meter: "api", Qty: 1, At: at(2, 0)})
	s.Record(Event{ID: "3", Customer: "acme", Meter: "api", Qty: 1, At: at(4, 0)})
	es := s.Events("acme", march)
	if len(es) != 3 || es[0].ID != "1" || es[2].ID != "2" {
		t.Errorf("Events = %v", es)
	}
	if got := s.Meters("acme", march); !slices.Equal(got, []string{"api", "gb"}) {
		t.Errorf("Meters = %v", got)
	}
}

func TestParseAgg(t *testing.T) {
	for s, want := range map[string]Agg{"sum": Sum, "": Sum, "MAX": Max, " last ": Last} {
		got, err := ParseAgg(s)
		if err != nil || got != want {
			t.Errorf("ParseAgg(%q) = %v, %v", s, got, err)
		}
	}
	if _, err := ParseAgg("avg"); err == nil {
		t.Error("ParseAgg(avg) should fail")
	}
}
