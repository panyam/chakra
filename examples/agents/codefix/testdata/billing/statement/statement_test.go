package statement

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"example.com/billing/calendar"
	"example.com/billing/catalog"
	"example.com/billing/invoice"
	"example.com/billing/ledger"
	"example.com/billing/metering"
	"example.com/billing/money"
	"example.com/billing/promo"
	"example.com/billing/tax"
)

var acme = invoice.Customer{ID: "acme", Name: "Acme Corp", Region: "US-CA", Currency: money.USD}

func day(m time.Month, d int) time.Time { return time.Date(2026, m, d, 15, 0, 0, 0, time.UTC) }

func diff(t *testing.T, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < max(len(g), len(w)); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			t.Errorf("line %d:\n got  %q\n want %q", i+1, gl, wl)
		}
	}
}

func render(t *testing.T, l *ledger.Ledger, now time.Time) string {
	t.Helper()
	var b strings.Builder
	if err := Account(&b, acme, l, now); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestAccount(t *testing.T) {
	l := ledger.New(money.USD)
	l.Post("INV-2026-0001", 6526, day(2, 1), day(2, 15))
	l.Post("INV-2026-0002", 123456, day(3, 1), day(3, 15))
	l.Pay(6526, day(2, 10))
	got := render(t, l, day(4, 2))
	want := `Statement for Acme Corp (acme)
As of 2026-04-02

2026-03-01  Invoice  INV-2026-0002      USD 1,234.56
2026-02-10  Payment                       USD -65.26
2026-02-01  Invoice  INV-2026-0001         USD 65.26

Balance                                 USD 1,234.56
Overdue under 30 days                   USD 1,234.56
Last payment USD 65.26 on 2026-02-10
`
	diff(t, got, want)
}

func TestAccountShowsTheLatestPayment(t *testing.T) {
	l := ledger.New(money.USD)
	l.Post("INV-2026-0001", 20000, day(3, 1), day(3, 31))
	l.Pay(5000, day(3, 5))
	l.Pay(7500, day(3, 20))
	got := render(t, l, day(3, 25))
	if !strings.Contains(got, "Last payment USD 75.00 on 2026-03-20\n") {
		t.Errorf("statement:\n%s\nwant the last payment to be USD 75.00 on 2026-03-20", got)
	}
}

func TestAccountRefund(t *testing.T) {
	l := ledger.New(money.USD)
	l.Post("INV-2026-0001", 5000, day(3, 1), day(3, 31))
	l.Pay(5000, day(3, 3))
	if err := l.Refund("INV-2026-0001", 2000, day(3, 9)); err != nil {
		t.Fatal(err)
	}
	got := render(t, l, day(3, 10))
	want := `Statement for Acme Corp (acme)
As of 2026-03-10

2026-03-09  Refund   INV-2026-0001         USD 20.00
2026-03-03  Payment                       USD -50.00
2026-03-01  Invoice  INV-2026-0001         USD 50.00

Balance                                    USD 20.00
Last payment USD 50.00 on 2026-03-03
`
	diff(t, got, want)
}

func TestInvoiceText(t *testing.T) {
	inv := &invoice.Invoice{
		Number:   "INV-2026-0007",
		Customer: acme,
		Period:   calendar.Period{Start: day(3, 1).Truncate(24 * time.Hour), End: day(4, 1).Truncate(24 * time.Hour)},
		Issued:   day(4, 1),
		Due:      day(4, 15),
		Lines: []invoice.Line{
			{Desc: "Seat", Qty: 5, Amount: 6000, Discount: 600, Net: 5400, Tax: 392},
			{Desc: "API calls", Qty: 2500, Amount: 85, Net: 85, Tax: 6},
		},
		Subtotal: 6085, Discount: 600, Tax: 398, Total: 5883,
	}
	var b strings.Builder
	if err := Invoice(&b, inv); err != nil {
		t.Fatal(err)
	}
	want := `Invoice INV-2026-0007 for Acme Corp
Period 2026-03-01 – 2026-03-31, issued 2026-04-01, due 2026-04-15

Seat                                      5        USD 60.00
  discount                                         USD -6.00
API calls                              2500         USD 0.85

Subtotal                                           USD 60.85
Discount                                           USD -6.00
Tax                                                 USD 3.98
Total                                              USD 58.83
`
	diff(t, b.String(), want)
}

// A customer in New York who starts on March 20 pays for 12 of March's 31
// days, the same as anyone else.
func TestInvoiceTextNewYorkSignup(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	cat, _ := catalog.New(catalog.Product{SKU: "SEAT", Name: "Seat", Interval: catalog.Monthly, Price: 1200})
	taxes := tax.NewTable()
	taxes.Set("US-NY", "", tax.Rate{Name: "NY sales tax", BPS: 400})
	b := &invoice.Builder{Catalog: cat, Taxes: taxes, Usage: metering.NewStore(), Coupons: promo.NewBook(), TermsDays: 14}
	c := invoice.Customer{ID: "bodega", Name: "Bodega LLC", Region: "US-NY", Currency: money.USD, Location: ny}
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, ny)
	march := calendar.Monthly(anchor, 2)
	start := time.Date(2026, 3, 20, 11, 0, 0, 0, ny)
	inv, err := b.Build(c, []invoice.Subscription{{SKU: "SEAT", Qty: 1, Start: start}}, march, march.End)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	Invoice(&out, inv)
	want := `Invoice INV-2026-0001 for Bodega LLC
Period 2026-03-01 – 2026-03-31, issued 2026-04-01, due 2026-04-15

Seat from 2026-03-20                      1         USD 4.65

Subtotal                                            USD 4.65
Tax                                                 USD 0.19
Total                                               USD 4.84
`
	diff(t, out.String(), want)
}

// A Tokyo customer's dates are Tokyo dates, though the times are written in
// UTC: 15:30 UTC on December 31 is already New Year's Day in Tokyo.
func TestTokyoDates(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := catalog.New(catalog.Product{SKU: "SEAT", Name: "Seat", Interval: catalog.Monthly, Price: 3100})
	taxes := tax.NewTable()
	taxes.Set("JP", "", tax.Rate{Name: "JP consumption tax", BPS: 1000})
	b := &invoice.Builder{Catalog: cat, Taxes: taxes, Usage: metering.NewStore(), Coupons: promo.NewBook(), TermsDays: 14}
	c := invoice.Customer{ID: "kaisha", Name: "Kaisha KK", Region: "JP", Currency: money.USD, Location: tokyo}
	december := calendar.Monthly(time.Date(2026, 1, 1, 0, 0, 0, 0, tokyo), 11)
	start := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	issued := time.Date(2026, 12, 31, 15, 30, 0, 0, time.UTC)
	inv, err := b.Build(c, []invoice.Subscription{{SKU: "SEAT", Qty: 1, Start: start}}, december, issued)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Number != "INV-2027-0001" {
		t.Errorf("number %s, want INV-2027-0001", inv.Number)
	}
	var out strings.Builder
	Invoice(&out, inv)
	for _, want := range []string{"Seat from 2026-12-20 ", "issued 2027-01-01,"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("invoice text has no %q:\n%s", want, out.String())
		}
	}
	l := ledger.New(money.USD)
	l.Post(inv.Number, inv.Total, inv.Issued, inv.Due)
	out.Reset()
	Account(&out, c, l, issued)
	if !strings.Contains(out.String(), "As of 2027-01-01\n") {
		t.Errorf("statement has no \"As of 2027-01-01\":\n%s", out.String())
	}
}
