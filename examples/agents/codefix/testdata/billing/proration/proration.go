// Package proration charges for part of a billing period: a subscription
// that starts partway through, or a change of quantity mid-period.
package proration

import (
	"fmt"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/money"
)

// Fraction is the share of a period: Num days out of Den.
type Fraction struct {
	Num, Den int64
}

// String writes f as "12/31".
func (f Fraction) String() string { return fmt.Sprintf("%d/%d", f.Num, f.Den) }

// Of returns f of a, rounded half up.
func (f Fraction) Of(a money.Amount) money.Amount {
	if f.Den == 0 {
		return 0
	}
	return a.MulFrac(f.Num, f.Den, money.HalfUp)
}

// Left returns the share of p left from at, counted in whole days in p's
// time zone. The day at falls on counts as left. A time before p leaves all
// of it, and a time after p leaves none.
func Left(p calendar.Period, at time.Time) Fraction {
	total := int64(p.Days())
	switch {
	case !at.After(p.Start):
		return Fraction{total, total}
	case !at.Before(p.End):
		return Fraction{0, total}
	}
	from := calendar.StartOfDay(at, p.Start.Location())
	return Fraction{int64(calendar.Period{Start: from, End: p.End}.Days()), total}
}

// Used returns the share of p used before at: one minus Left.
func Used(p calendar.Period, at time.Time) Fraction {
	l := Left(p, at)
	return Fraction{l.Den - l.Num, l.Den}
}

// Change is a switch from one recurring price to another partway through a
// period, such as adding seats.
type Change struct {
	Period calendar.Period
	At     time.Time
	// OldPrice and NewPrice are what the whole period costs at the old and
	// the new quantity.
	OldPrice, NewPrice money.Amount
}

// Credit gives back the unused share of the old price. It is negative.
func (c Change) Credit() money.Amount {
	return Left(c.Period, c.At).Of(-c.OldPrice)
}

// Charge is the new price for the share of the period that is left.
func (c Change) Charge() money.Amount {
	return Left(c.Period, c.At).Of(c.NewPrice)
}

// Net is what the change costs this period: the charge less the credit.
func (c Change) Net() money.Amount { return c.Charge() + c.Credit() }
