// Package pricing prices a quantity under a tiered schedule, the way
// metered products such as API calls or storage are sold.
package pricing

import (
	"errors"
	"fmt"

	"example.com/billing/money"
)

// Tier is one step of a schedule.
type Tier struct {
	// UpTo is where the tier ends. Zero means it has no end, and only the
	// last tier may leave it zero.
	UpTo int64
	// Unit is the price of Per units in this tier. A Per of zero means one,
	// so Unit is then the price of each unit.
	Unit money.Amount
	Per  int64
	// Flat is charged once when any of the quantity falls in this tier.
	Flat money.Amount
}

func (t Tier) per() int64 {
	if t.Per <= 0 {
		return 1
	}
	return t.Per
}

// cost is units at the tier's unit price, rounded half up.
func (t Tier) cost(units int64) money.Amount {
	return money.Amount(money.Div(units*int64(t.Unit), t.per(), money.HalfUp))
}

// Mode says how a schedule's tiers combine.
type Mode int

const (
	// Graduated prices each unit at the tier it falls in, so the first
	// thousand calls cost the first tier's price even in a busy month.
	Graduated Mode = iota
	// Volume prices every unit at the one tier the whole quantity reaches.
	Volume
)

// String names the mode.
func (m Mode) String() string {
	if m == Volume {
		return "volume"
	}
	return "graduated"
}

// Schedule is a list of tiers in order.
type Schedule struct {
	Mode  Mode
	Tiers []Tier
}

// Errors from Price and Validate.
var (
	ErrNegative = errors.New("pricing: negative quantity")
	ErrTiers    = errors.New("pricing: bad tiers")
)

// Validate checks that the tiers rise and that only the last one is open
// ended.
func (s *Schedule) Validate() error {
	if len(s.Tiers) == 0 {
		return fmt.Errorf("%w: no tiers", ErrTiers)
	}
	var prev int64
	for i, t := range s.Tiers {
		last := i == len(s.Tiers)-1
		switch {
		case t.UpTo == 0 && !last:
			return fmt.Errorf("%w: tier %d has no end but isn't last", ErrTiers, i)
		case t.UpTo != 0 && t.UpTo <= prev:
			return fmt.Errorf("%w: tier %d ends at %d, not after %d", ErrTiers, i, t.UpTo, prev)
		case t.Unit < 0 || t.Flat < 0:
			return fmt.Errorf("%w: tier %d has a negative price", ErrTiers, i)
		}
		prev = t.UpTo
	}
	return nil
}

// Price returns what qty units cost under s.
func (s *Schedule) Price(qty int64) (money.Amount, error) {
	if qty < 0 {
		return 0, fmt.Errorf("%w: %d", ErrNegative, qty)
	}
	if s.Mode == Volume {
		return s.volume(qty), nil
	}
	return s.graduated(qty), nil
}

func (s *Schedule) graduated(qty int64) money.Amount {
	var total money.Amount
	var prev int64
	for _, t := range s.Tiers {
		if qty <= prev {
			break
		}
		top := qty
		if t.UpTo != 0 && t.UpTo < qty {
			top = t.UpTo
		}
		total += t.Flat + t.cost(top-prev)
		if t.UpTo == 0 {
			break
		}
		prev = t.UpTo
	}
	return total
}

func (s *Schedule) volume(qty int64) money.Amount {
	if qty == 0 {
		return 0
	}
	for _, t := range s.Tiers {
		if t.UpTo == 0 || qty <= t.UpTo {
			return t.Flat + t.cost(qty)
		}
	}
	// A quantity past the last tier's end: price it there.
	last := s.Tiers[len(s.Tiers)-1]
	return last.Flat + last.cost(qty)
}

// Describe writes the schedule one tier per line, for a price sheet.
func (s *Schedule) Describe(c money.Currency) []string {
	out := make([]string, 0, len(s.Tiers))
	var from int64 = 1
	for _, t := range s.Tiers {
		rng := fmt.Sprintf("%d+", from)
		if t.UpTo != 0 {
			rng = fmt.Sprintf("%d–%d", from, t.UpTo)
		}
		line := fmt.Sprintf("%s: %s per %d", rng, money.Format(t.Unit, c), t.per())
		if t.Flat != 0 {
			line += " + " + money.Format(t.Flat, c)
		}
		out = append(out, line)
		from = t.UpTo + 1
	}
	return out
}
