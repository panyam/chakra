// Package promo holds coupon codes and works out what they take off an
// invoice's lines.
package promo

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/money"
)

// Kind is what sort of discount a coupon gives.
type Kind int

const (
	// Percent takes a share of the lines it applies to.
	Percent Kind = iota
	// Fixed takes a set amount, spread over the lines it applies to.
	Fixed
)

// Coupon is a discount code.
type Coupon struct {
	Code string
	Kind Kind
	// BPS is a Percent coupon's share in basis points: 1500 is 15%.
	BPS int64
	// Off is what a Fixed coupon takes off, in the invoice's currency.
	Off money.Amount
	// SKUs limits the coupon to lines for these products. Empty means
	// every line.
	SKUs []string
	// LastDay is when the coupon expires, as a date in the customer's time
	// zone. The zero Date means it never expires.
	LastDay calendar.Date
	// MaxUses caps how many times the coupon can be redeemed. Zero means
	// no cap.
	MaxUses int
	uses    int
}

// Line is an invoice line as a coupon sees it.
type Line struct {
	// ID is the line's position on the invoice.
	ID     int
	SKU    string
	Amount money.Amount
}

// ValidAt reports whether c can be used at t by a customer in loc.
func (c *Coupon) ValidAt(t time.Time, loc *time.Location) bool {
	if c.LastDay.IsZero() {
		return true
	}
	return !calendar.DateOf(t, loc).After(c.LastDay)
}

// Applicable returns the lines c applies to, in order.
func (c *Coupon) Applicable(lines []Line) []Line {
	if len(c.SKUs) == 0 {
		return lines
	}
	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		if slices.ContainsFunc(c.SKUs, func(s string) bool { return strings.EqualFold(s, l.SKU) }) {
			out = append(out, l)
		}
	}
	return out
}

// amountOff is what c takes off base, the total of the lines it applies to.
func (c *Coupon) amountOff(base money.Amount) money.Amount {
	if c.Kind == Percent {
		return base.Percent(c.BPS, money.HalfUp)
	}
	return min(c.Off, base)
}

// Discounts works out what coupons take off lines, and returns the
// discount for each line in the order of lines. Each coupon's discount is
// spread over the lines it applies to in proportion to what is left of
// them, so no line goes below zero.
func Discounts(lines []Line, coupons []*Coupon) []money.Amount {
	off := make([]money.Amount, len(lines))
	pos := make(map[int]int, len(lines))
	for i, l := range lines {
		pos[l.ID] = i
	}
	ordered := slices.Clone(coupons)
	slices.SortStableFunc(ordered, func(a, b *Coupon) int { return cmp.Compare(a.Kind, b.Kind) })
	for _, c := range ordered {
		applies := c.Applicable(lines)
		left := make([]money.Amount, len(applies))
		var base money.Amount
		for k, l := range applies {
			left[k] = l.Amount - off[pos[l.ID]]
			base += left[k]
		}
		for k, part := range money.Allocate(c.amountOff(base), left) {
			off[pos[applies[k].ID]] += part
		}
	}
	return off
}

// Errors from Redeem.
var (
	ErrUnknown = errors.New("promo: unknown coupon")
	ErrExpired = errors.New("promo: coupon expired")
	ErrUsedUp  = errors.New("promo: coupon used up")
)

// Book holds the coupons customers can redeem. Codes match without regard
// to case.
type Book struct {
	coupons map[string]*Coupon
}

// NewBook returns a book holding cs.
func NewBook(cs ...Coupon) *Book {
	b := &Book{coupons: make(map[string]*Coupon)}
	for _, c := range cs {
		c.Code = strings.ToUpper(c.Code)
		b.coupons[c.Code] = &c
	}
	return b
}

// Redeem checks that code can be used at t by a customer in loc, and counts
// one use of it.
func (b *Book) Redeem(code string, t time.Time, loc *time.Location) (*Coupon, error) {
	c, ok := b.coupons[strings.ToUpper(strings.TrimSpace(code))]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %q", ErrUnknown, code)
	case !c.ValidAt(t, loc):
		return nil, fmt.Errorf("%w: %s ended %s", ErrExpired, c.Code, c.LastDay)
	case c.MaxUses > 0 && c.uses >= c.MaxUses:
		return nil, fmt.Errorf("%w: %s", ErrUsedUp, c.Code)
	}
	c.uses++
	return c, nil
}

// Uses returns how many times code has been redeemed.
func (b *Book) Uses(code string) int {
	if c, ok := b.coupons[strings.ToUpper(code)]; ok {
		return c.uses
	}
	return 0
}
