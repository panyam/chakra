// Package metering stores usage events, such as API calls or gigabytes
// stored, and adds them up per customer, meter and billing period.
package metering

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"example.com/billing/calendar"
)

// Agg says how a meter's events add up over a period.
type Agg int

const (
	// Sum adds the quantities, as for API calls.
	Sum Agg = iota
	// Max takes the largest quantity, as for peak seats.
	Max
	// Last takes the latest reading by time, as for gigabytes stored.
	Last
)

// String names the aggregation.
func (a Agg) String() string {
	switch a {
	case Sum:
		return "sum"
	case Max:
		return "max"
	case Last:
		return "last"
	}
	return fmt.Sprintf("Agg(%d)", int(a))
}

// ParseAgg reads an aggregation's name.
func ParseAgg(s string) (Agg, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "sum", "":
		return Sum, nil
	case "max":
		return Max, nil
	case "last":
		return Last, nil
	}
	return 0, fmt.Errorf("metering: unknown aggregation %q", s)
}

// Event is one usage report from a customer's systems.
type Event struct {
	// ID is the customer's own ID for the event. Senders retry, so the same
	// event can arrive more than once.
	ID       string
	Customer string
	Meter    string
	Qty      int64
	At       time.Time
}

// eventKey identifies an event for deduplication.
type eventKey struct {
	customer, id string
}

// Store keeps usage events in the order they arrived. The zero value is
// ready to use.
type Store struct {
	events []Event
	seen   map[eventKey]bool
}

// NewStore returns an empty store.
func NewStore() *Store { return &Store{} }

// Record adds e, unless the store already has it, and reports whether it
// was added.
func (s *Store) Record(e Event) bool {
	if s.seen == nil {
		s.seen = make(map[eventKey]bool)
	}
	k := eventKey{customer: e.Customer, id: e.ID}
	if s.seen[k] {
		return false
	}
	s.seen[k] = true
	s.events = append(s.events, e)
	return true
}

// Len returns how many events the store holds.
func (s *Store) Len() int { return len(s.events) }

// Usage adds up customer's events on meter that fall in p.
func (s *Store) Usage(customer, meter string, agg Agg, p calendar.Period) int64 {
	var total int64
	var latest time.Time
	found := false
	for _, e := range s.events {
		if e.Customer != customer || e.Meter != meter || !p.Contains(e.At) {
			continue
		}
		switch agg {
		case Sum:
			total += e.Qty
		case Max:
			if !found || e.Qty > total {
				total = e.Qty
			}
		case Last:
			if !found || !e.At.Before(latest) {
				total, latest = e.Qty, e.At
			}
		}
		found = true
	}
	return total
}

// Events returns customer's events in p, oldest first.
func (s *Store) Events(customer string, p calendar.Period) []Event {
	var out []Event
	for _, e := range s.events {
		if e.Customer == customer && p.Contains(e.At) {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return a.At.Compare(b.At) })
	return out
}

// Meters returns the names of the meters customer reported on in p,
// sorted.
func (s *Store) Meters(customer string, p calendar.Period) []string {
	var names []string
	for _, e := range s.Events(customer, p) {
		if !slices.Contains(names, e.Meter) {
			names = append(names, e.Meter)
		}
	}
	slices.Sort(names)
	return names
}
