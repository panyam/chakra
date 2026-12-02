package csvio

import (
	"errors"
	"strings"
	"testing"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/catalog"
	"example.com/billing/invoice"
	"example.com/billing/metering"
	"example.com/billing/money"
	"example.com/billing/pricing"
	"example.com/billing/promo"
	"example.com/billing/tax"
)

var march = calendar.Period{
	Start: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	End:   time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
}

func TestImportUsage(t *testing.T) {
	in := `At, Qty ,meter,customer,ID,note
2026-03-02T10:00:00Z,120,api,acme,e-1,first

2026-03-02T11:00:00Z,30,api,acme,e-2,
2026-03-02T10:00:00Z,120,api,acme,e-1,a retry
`
	var s metering.Store
	n, err := ImportUsage(strings.NewReader(in), &s)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("imported %d events, want 2", n)
	}
	if got := s.Usage("acme", "api", metering.Sum, march); got != 150 {
		t.Errorf("usage %d, want 150", got)
	}
}

// Event IDs come from each customer's own systems, so two customers can
// send the same one.
func TestImportUsageTwoCustomersSameIDs(t *testing.T) {
	in := `id,customer,meter,qty,at
evt-0001,acme,api,500,2026-03-02T10:00:00Z
evt-0002,acme,api,250,2026-03-03T10:00:00Z
evt-0001,globex,api,900,2026-03-02T12:00:00Z
evt-0002,globex,api,100,2026-03-04T12:00:00Z
`
	var s metering.Store
	n, err := ImportUsage(strings.NewReader(in), &s)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Errorf("imported %d events, want 4", n)
	}
	if got := s.Usage("globex", "api", metering.Sum, march); got != 1000 {
		t.Errorf("globex usage %d, want 1000", got)
	}
}

func TestImportUsageErrors(t *testing.T) {
	cases := map[string]string{
		"no qty column": "id,customer,meter,at\n",
		"bad qty":       "id,customer,meter,qty,at\ne,acme,api,lots,2026-03-02T10:00:00Z\n",
		"bad time":      "id,customer,meter,qty,at\ne,acme,api,1,yesterday\n",
		"no id":         "id,customer,meter,qty,at\n,acme,api,1,2026-03-02T10:00:00Z\n",
	}
	for name, in := range cases {
		if _, err := ImportUsage(strings.NewReader(in), &metering.Store{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ImportUsage(strings.NewReader("id,qty\n"), &metering.Store{}); !errors.Is(err, ErrHeader) {
		t.Errorf("missing columns: %v, want ErrHeader", err)
	}
}

func products(t *testing.T) *catalog.Catalog {
	t.Helper()
	c, err := catalog.New(
		catalog.Product{SKU: "SEAT", Name: "Seat", Interval: catalog.Monthly, Price: 1},
		catalog.Product{SKU: "BOOK", Name: "Handbook", Interval: catalog.OneTime, Price: 1},
		catalog.Product{SKU: "KIT", Name: "Starter kit", Interval: catalog.OneTime, Price: 1},
	)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestImportPrices(t *testing.T) {
	c := products(t)
	in := "sku,price\nseat,12.5\nbook,\"1,200.00\"\nkit,7\n"
	n, err := ImportPrices(strings.NewReader(in), c, money.USD)
	if err != nil || n != 3 {
		t.Fatalf("ImportPrices = %d, %v", n, err)
	}
	for sku, want := range map[string]money.Amount{"SEAT": 1250, "BOOK": 120000, "KIT": 700} {
		if p, _ := c.Lookup(sku); p.Price != want {
			t.Errorf("%s costs %s, want %s", sku, money.Format(p.Price, money.USD), money.Format(want, money.USD))
		}
	}
	if _, err := ImportPrices(strings.NewReader("sku,price\nnope,1\n"), c, money.USD); !errors.Is(err, catalog.ErrUnknown) {
		t.Errorf("unknown SKU: %v", err)
	}
}

// v1 files wrote 12 dollars and 5 cents as "12.5".
func TestImportLegacyPrices(t *testing.T) {
	c := products(t)
	in := "# v1 export\nseat;12.5\nbook;1999c\n\nkit;300\n"
	n, err := ImportLegacyPrices(strings.NewReader(in), c)
	if err != nil || n != 3 {
		t.Fatalf("ImportLegacyPrices = %d, %v", n, err)
	}
	for sku, want := range map[string]money.Amount{"SEAT": 1205, "BOOK": 1999, "KIT": 300} {
		if p, _ := c.Lookup(sku); p.Price != want {
			t.Errorf("%s costs %d, want %d", sku, p.Price, want)
		}
	}
}

func TestExportInvoice(t *testing.T) {
	cat, _ := catalog.New(
		catalog.Product{SKU: "SEAT", Name: "Seat", Interval: catalog.Monthly, Price: 1200},
		catalog.Product{SKU: "API", Name: "API calls", Meter: "api", Schedule: &pricing.Schedule{Tiers: []pricing.Tier{{Unit: 40, Per: 1000}}}},
	)
	taxes := tax.NewTable()
	taxes.Set("US-CA", "", tax.Rate{BPS: 725})
	usage := metering.NewStore()
	in := `id,customer,meter,qty,at
a1,acme,api,1000,2026-03-10T09:00:00Z
a2,acme,api,1500,2026-04-01T00:00:00Z
a3,acme,api,250,2026-02-28T23:59:59Z
`
	if _, err := ImportUsage(strings.NewReader(in), usage); err != nil {
		t.Fatal(err)
	}
	b := &invoice.Builder{Catalog: cat, Taxes: taxes, Usage: usage, Coupons: promo.NewBook(promo.Coupon{Code: "WELCOME", Kind: promo.Fixed, Off: 300})}
	acme := invoice.Customer{ID: "acme", Name: "Acme Corp", Region: "US-CA", Currency: money.USD}
	subs := []invoice.Subscription{{SKU: "SEAT", Qty: 2, Start: march.Start}, {SKU: "API", Start: march.Start}}
	inv, err := b.Build(acme, subs, march, march.End, "welcome")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := ExportInvoice(&out, inv); err != nil {
		t.Fatal(err)
	}
	want := `sku,description,qty,amount,discount,tax,total
SEAT,Seat,2,24.00,2.95,1.53,22.58
API,API calls,1000,0.40,0.05,0.03,0.38
,total,,24.40,3.00,1.56,22.96
`
	if out.String() != want {
		t.Errorf("export:\n%s\nwant:\n%s", out.String(), want)
	}
}
