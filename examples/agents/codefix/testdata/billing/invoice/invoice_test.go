package invoice

import (
	"errors"
	"testing"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/catalog"
	"example.com/billing/metering"
	"example.com/billing/money"
	"example.com/billing/pricing"
	"example.com/billing/promo"
	"example.com/billing/tax"
)

var apiCalls = &pricing.Schedule{Mode: pricing.Graduated, Tiers: []pricing.Tier{
	{UpTo: 1000, Unit: 40, Per: 1000},
	{UpTo: 10000, Unit: 30, Per: 1000},
	{Unit: 20, Per: 1000},
}}

func utc(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }

var march = calendar.Period{Start: utc(3, 1), End: utc(4, 1)}

var acme = Customer{ID: "acme", Name: "Acme Corp", Region: "US-CA", Currency: money.USD}

func builder(t *testing.T) *Builder {
	t.Helper()
	cat, err := catalog.New(
		catalog.Product{SKU: "SEAT", Name: "Seat", Interval: catalog.Monthly, Price: 1200},
		catalog.Product{SKU: "API", Name: "API calls", Meter: "api", Agg: metering.Sum, Schedule: apiCalls},
		catalog.Product{SKU: "BOOK", Name: "Handbook", Interval: catalog.OneTime, Price: 2500, TaxCode: "books"},
		catalog.Product{SKU: "KIT", Name: "Starter kit", Interval: catalog.OneTime, Price: 11900},
	)
	if err != nil {
		t.Fatal(err)
	}
	taxes := tax.NewTable()
	taxes.Set("US-CA", "", tax.Rate{Name: "CA sales tax", BPS: 725})
	taxes.Set("US-CA", "books", tax.Rate{Name: "CA books", BPS: 0})
	taxes.Set("DE", "", tax.Rate{Name: "DE VAT", BPS: 1900, Inclusive: true})
	coupons := promo.NewBook(
		promo.Coupon{Code: "TENOFF", Kind: promo.Fixed, Off: 1000},
		promo.Coupon{Code: "FIVEOFF", Kind: promo.Fixed, Off: 500},
		promo.Coupon{Code: "BOOKS20", Kind: promo.Percent, BPS: 2000, SKUs: []string{"BOOK"}},
	)
	return &Builder{Catalog: cat, Taxes: taxes, Usage: metering.NewStore(), Coupons: coupons, TermsDays: 14}
}

func build(t *testing.T, b *Builder, c Customer, subs []Subscription, codes ...string) *Invoice {
	t.Helper()
	inv, err := b.Build(c, subs, march, utc(4, 1), codes...)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

type want struct {
	qty                       int64
	amount, discount, net, tx money.Amount
}

func check(t *testing.T, inv *Invoice, ws []want) {
	t.Helper()
	if len(inv.Lines) != len(ws) {
		t.Fatalf("%d lines, want %d: %+v", len(inv.Lines), len(ws), inv.Lines)
	}
	for i, w := range ws {
		l := inv.Lines[i]
		got := want{l.Qty, l.Amount, l.Discount, l.Net, l.Tax}
		if got != w {
			t.Errorf("line %d (%s): qty %d, amount %d, discount %d, net %d, tax %d; want qty %d, amount %d, discount %d, net %d, tax %d",
				i, l.Desc, got.qty, got.amount, got.discount, got.net, got.tx, w.qty, w.amount, w.discount, w.net, w.tx)
		}
	}
}

func TestMonthlyInvoice(t *testing.T) {
	b := builder(t)
	b.Usage.Record(metering.Event{ID: "1", Customer: "acme", Meter: "api", Qty: 2000, At: utc(3, 3)})
	b.Usage.Record(metering.Event{ID: "2", Customer: "acme", Meter: "api", Qty: 500, At: utc(3, 30)})
	inv := build(t, b, acme, []Subscription{{SKU: "seat", Qty: 5, Start: utc(1, 1)}, {SKU: "api", Start: utc(1, 1)}})
	check(t, inv, []want{
		{5, 6000, 0, 6000, 435},
		{2500, 85, 0, 85, 6},
	})
	if inv.Subtotal != 6085 || inv.Tax != 441 || inv.Total != 6526 {
		t.Errorf("subtotal %d, tax %d, total %d", inv.Subtotal, inv.Tax, inv.Total)
	}
	if inv.Number != "INV-2026-0001" || !inv.Due.Equal(utc(4, 15)) {
		t.Errorf("number %s, due %s", inv.Number, inv.Due)
	}
	if inv2 := build(t, b, acme, nil); inv2.Number != "INV-2026-0002" {
		t.Errorf("second number %s", inv2.Number)
	}
}

func TestSignupMidMonth(t *testing.T) {
	inv := build(t, builder(t), acme, []Subscription{{SKU: "SEAT", Qty: 1, Start: utc(3, 20).Add(15 * time.Hour)}})
	check(t, inv, []want{{1, 465, 0, 465, 34}})
	if inv.Lines[0].Desc != "Seat from 2026-03-20" {
		t.Errorf("desc %q", inv.Lines[0].Desc)
	}
}

func TestNotStartedYet(t *testing.T) {
	inv := build(t, builder(t), acme, []Subscription{{SKU: "SEAT", Qty: 1, Start: utc(4, 1)}, {SKU: "BOOK", Qty: 1, Start: utc(2, 1)}})
	if len(inv.Lines) != 0 || inv.Total != 0 {
		t.Errorf("lines %+v", inv.Lines)
	}
}

// A coupon is spread over the lines in proportion, and only the seat is
// taxed, so where the odd cent of discount goes changes the tax.
func TestCouponSplitOverTaxedAndUntaxedLines(t *testing.T) {
	inv := build(t, builder(t), acme, []Subscription{{SKU: "SEAT", Qty: 1, Start: utc(1, 1)}, {SKU: "BOOK", Qty: 1, Start: utc(3, 5)}}, "TENOFF")
	check(t, inv, []want{
		{1, 1200, 324, 876, 64},
		{1, 2500, 676, 1824, 0},
	})
	if inv.Total != 2764 {
		t.Errorf("total %d, want 2764", inv.Total)
	}
}

func TestProductCouponAndStoreWideCoupon(t *testing.T) {
	b := builder(t)
	b.Usage.Record(metering.Event{ID: "1", Customer: "acme", Meter: "api", Qty: 2500, At: utc(3, 3)})
	subs := []Subscription{{SKU: "SEAT", Qty: 5, Start: utc(1, 1)}, {SKU: "BOOK", Qty: 1, Start: utc(3, 5)}, {SKU: "API", Start: utc(1, 1)}}
	inv := build(t, b, acme, subs, "FIVEOFF", "BOOKS20")
	check(t, inv, []want{
		{5, 6000, 371, 5629, 408},
		{1, 2500, 624, 1876, 0},
		{2500, 85, 5, 80, 6},
	})
}

func TestSeatUpgradeMidMonth(t *testing.T) {
	subs := []Subscription{{SKU: "SEAT", Qty: 5, Start: utc(1, 1), Change: &QtyChange{At: utc(3, 16).Add(10 * time.Hour), Qty: 8}}}
	inv := build(t, builder(t), acme, subs)
	check(t, inv, []want{
		{5, 6000, 0, 6000, 435},
		{5, -3097, 0, -3097, -225},
		{8, 4955, 0, 4955, 359},
	})
	if inv.Total != 8427 {
		t.Errorf("total %d, want 8427", inv.Total)
	}
}

func TestGermanPricesIncludeVAT(t *testing.T) {
	de := Customer{ID: "kraft", Name: "Kraft GmbH", Region: "DE", Currency: money.EUR}
	inv := build(t, builder(t), de, []Subscription{{SKU: "KIT", Qty: 1, Start: utc(3, 2)}})
	check(t, inv, []want{{1, 11900, 0, 10000, 1900}})
	if inv.Total != 11900 {
		t.Errorf("total %d, want 11900: the price already includes VAT", inv.Total)
	}
}

func TestTaxExempt(t *testing.T) {
	c := acme
	c.Region, c.TaxExempt = "FR", true
	inv := build(t, builder(t), c, []Subscription{{SKU: "SEAT", Qty: 1, Start: utc(1, 1)}})
	check(t, inv, []want{{1, 1200, 0, 1200, 0}})
}

func TestUnknownRegionFails(t *testing.T) {
	c := acme
	c.Region = "FR"
	_, err := builder(t).Build(c, []Subscription{{SKU: "SEAT", Qty: 1, Start: utc(1, 1)}}, march, utc(4, 1))
	if !errors.Is(err, ErrNoTaxRate) {
		t.Errorf("Build for a region with no rate: %v, want ErrNoTaxRate", err)
	}
}

func TestUnknownSKU(t *testing.T) {
	_, err := builder(t).Build(acme, []Subscription{{SKU: "NOPE"}}, march, utc(4, 1))
	if !errors.Is(err, ErrUnknownSKU) {
		t.Errorf("Build: %v, want ErrUnknownSKU", err)
	}
}

// A usage correction can't take a period's usage below zero.
func TestNegativeUsageFails(t *testing.T) {
	b := builder(t)
	b.Usage.Record(metering.Event{ID: "1", Customer: "acme", Meter: "api", Qty: 200, At: utc(3, 3)})
	b.Usage.Record(metering.Event{ID: "2", Customer: "acme", Meter: "api", Qty: -300, At: utc(3, 4)})
	_, err := b.Build(acme, []Subscription{{SKU: "API", Start: utc(1, 1)}}, march, utc(4, 1))
	if !errors.Is(err, pricing.ErrNegative) {
		t.Errorf("Build: %v, want pricing.ErrNegative", err)
	}
}

func TestDueDateMovesOffWeekend(t *testing.T) {
	b := builder(t)
	b.TermsDays = 30
	friday := time.Date(2026, 3, 6, 17, 0, 0, 0, time.UTC)
	inv, err := b.Build(acme, nil, march, friday)
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.Due.Format("Mon 2006-01-02"); got != "Mon 2026-04-06" {
		t.Errorf("due %s, want Mon 2026-04-06", got)
	}
}

// v1 invoices were due a set number of days after the period ended, even
// on a weekend, and imported ones keep that date.
func TestDueDateV1(t *testing.T) {
	if got := DueDate(march, 4); !got.Equal(utc(4, 5)) {
		t.Errorf("DueDate = %s, want 2026-04-05", got.Format(time.DateOnly))
	}
}
