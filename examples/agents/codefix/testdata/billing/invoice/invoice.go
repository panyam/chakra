// Package invoice builds a customer's invoice for a billing period from
// their subscriptions: recurring charges, prorated starts and changes,
// metered usage, coupons and tax.
package invoice

import (
	"errors"
	"fmt"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/catalog"
	"example.com/billing/metering"
	"example.com/billing/money"
	"example.com/billing/promo"
	"example.com/billing/proration"
	"example.com/billing/tax"
)

// Customer is who an invoice is for.
type Customer struct {
	ID   string
	Name string
	// Region is the customer's tax region, such as "US-CA" or "DE".
	Region   string
	Currency money.Currency
	// Location is the customer's time zone. Nil means UTC.
	Location  *time.Location
	TaxExempt bool
}

// Loc returns the customer's time zone.
func (c Customer) Loc() *time.Location {
	if c.Location == nil {
		return time.UTC
	}
	return c.Location
}

// Subscription is a product a customer pays for.
type Subscription struct {
	SKU string
	// Qty is how many units, such as seats. Metered products ignore it.
	Qty int64
	// Start is when the subscription began. A start partway through a
	// period charges only for what is left of it.
	Start time.Time
	// Change, if set, changes Qty partway through a period.
	Change *QtyChange
}

// QtyChange is a change of quantity at a moment.
type QtyChange struct {
	At  time.Time
	Qty int64
}

// Line is one row of an invoice.
type Line struct {
	SKU  string
	Desc string
	Qty  int64
	// Amount is the line's price before any discount. A credit is negative.
	Amount   money.Amount
	Discount money.Amount
	// Net is what the line comes to after the discount and without tax;
	// Tax is the tax on it.
	Net     money.Amount
	Tax     money.Amount
	TaxCode string
}

// Total is what the customer pays for the line.
func (l Line) Total() money.Amount { return l.Net + l.Tax }

// Invoice is a bill for one period.
type Invoice struct {
	Number   string
	Customer Customer
	Period   calendar.Period
	Issued   time.Time
	Due      time.Time
	Lines    []Line
	// Subtotal adds the lines' amounts, Discount their discounts, and Tax
	// their tax. Total is what the customer owes.
	Subtotal, Discount, Tax, Total money.Amount
}

// Errors from Build.
var (
	ErrUnknownSKU = errors.New("invoice: unknown SKU")
	ErrNoTaxRate  = errors.New("invoice: no tax rate")
)

// Builder makes invoices.
type Builder struct {
	Catalog *catalog.Catalog
	Taxes   *tax.Table
	Usage   *metering.Store
	Coupons *promo.Book
	// TermsDays is how many days after it is issued an invoice falls due.
	TermsDays int
	// Seq is the number of the last invoice built. Build counts on from
	// it.
	Seq int
}

// Build makes the invoice for c's subscriptions over p, issued at issued,
// with the coupon codes applied.
func (b *Builder) Build(c Customer, subs []Subscription, p calendar.Period, issued time.Time, codes ...string) (*Invoice, error) {
	inv := &Invoice{Customer: c, Period: p, Issued: issued}
	for _, s := range subs {
		prod, ok := b.Catalog.Lookup(s.SKU)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSKU, s.SKU)
		}
		lines, err := b.linesFor(c, prod, s, p)
		if err != nil {
			return nil, fmt.Errorf("invoice: %s: %w", prod.SKU, err)
		}
		inv.Lines = append(inv.Lines, lines...)
	}
	if err := b.discount(inv, codes); err != nil {
		return nil, err
	}
	if err := b.tax(inv); err != nil {
		return nil, err
	}
	inv.sum()
	b.Seq++
	inv.Number = fmt.Sprintf("INV-%d-%04d", issued.In(c.Loc()).Year(), b.Seq)
	inv.Due = calendar.NextBusinessDay(issued.AddDate(0, 0, b.TermsDays), c.Loc())
	return inv, nil
}

// linesFor returns the lines one subscription adds to an invoice for p.
func (b *Builder) linesFor(c Customer, prod catalog.Product, s Subscription, p calendar.Period) ([]Line, error) {
	line := Line{SKU: prod.SKU, Desc: prod.Name, Qty: s.Qty, TaxCode: prod.TaxCode}
	if prod.Metered() {
		line.Qty = b.Usage.Usage(c.ID, prod.Meter, prod.Agg, p)
		amount, err := prod.Schedule.Price(line.Qty)
		if err != nil {
			return nil, err
		}
		line.Amount = amount
		return []Line{line}, nil
	}
	if !s.Start.Before(p.End) {
		return nil, nil
	}
	full := prod.Price * money.Amount(s.Qty)
	if prod.Interval == catalog.OneTime {
		if !p.Contains(s.Start) {
			return nil, nil
		}
		line.Amount = full
		return []Line{line}, nil
	}
	line.Amount = full
	if p.Contains(s.Start) && !s.Start.Equal(p.Start) {
		line.Amount = proration.Left(p, s.Start).Of(full)
		line.Desc += " from " + day(s.Start, c)
	}
	if s.Change == nil || !p.Contains(s.Change.At) {
		return []Line{line}, nil
	}
	ch := proration.Change{
		Period:   p,
		At:       s.Change.At,
		OldPrice: full,
		NewPrice: prod.Price * money.Amount(s.Change.Qty),
	}
	when := day(s.Change.At, c)
	credit := Line{SKU: prod.SKU, Desc: prod.Name + " unused from " + when, Qty: s.Qty, Amount: ch.Credit(), TaxCode: prod.TaxCode}
	charge := Line{SKU: prod.SKU, Desc: prod.Name + " from " + when, Qty: s.Change.Qty, Amount: ch.Charge(), TaxCode: prod.TaxCode}
	return []Line{line, credit, charge}, nil
}

// day writes t's date in the customer's time zone.
func day(t time.Time, c Customer) string { return t.In(c.Loc()).Format(time.DateOnly) }

// discount redeems the coupon codes and spreads their discounts over the
// lines. Credits get no discount.
func (b *Builder) discount(inv *Invoice, codes []string) error {
	if len(codes) == 0 {
		return nil
	}
	var coupons []*promo.Coupon
	for _, code := range codes {
		c, err := b.Coupons.Redeem(code, inv.Issued, inv.Customer.Loc())
		if err != nil {
			return fmt.Errorf("invoice: %w", err)
		}
		coupons = append(coupons, c)
	}
	var pl []promo.Line
	for i, l := range inv.Lines {
		if l.Amount > 0 {
			pl = append(pl, promo.Line{ID: i, SKU: l.SKU, Amount: l.Amount})
		}
	}
	for k, off := range promo.Discounts(pl, coupons) {
		inv.Lines[pl[k].ID].Discount = off
	}
	return nil
}

// tax works out each line's net amount and tax.
func (b *Builder) tax(inv *Invoice) error {
	c := inv.Customer
	for i := range inv.Lines {
		l := &inv.Lines[i]
		amount := l.Amount - l.Discount
		if c.TaxExempt {
			l.Net = amount
			continue
		}
		rate, ok := b.Taxes.Lookup(c.Region, l.TaxCode)
		if !ok {
			return fmt.Errorf("%w: %s %q", ErrNoTaxRate, c.Region, l.TaxCode)
		}
		l.Net, l.Tax = rate.Split(amount)
	}
	return nil
}

// sum adds up the lines into the invoice's totals.
func (inv *Invoice) sum() {
	for _, l := range inv.Lines {
		inv.Subtotal += l.Amount
		inv.Discount += l.Discount
		inv.Tax += l.Tax
		inv.Total += l.Total()
	}
}
