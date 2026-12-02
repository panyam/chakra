package tax

import (
	"slices"
	"testing"

	"example.com/billing/money"
)

func table() *Table {
	t := NewTable()
	t.Set("US", "", Rate{Name: "no tax", BPS: 0})
	t.Set("US-CA", "", Rate{Name: "CA sales tax", BPS: 725})
	t.Set("us-ca", "Books", Rate{Name: "CA books", BPS: 0})
	t.Set("US", "digital", Rate{Name: "US digital", BPS: 100})
	t.Set("DE", "", Rate{Name: "DE VAT", BPS: 1900, Inclusive: true})
	return t
}

func TestLookup(t *testing.T) {
	tab := table()
	cases := []struct {
		region, code, want string
	}{
		{"US-CA", "", "CA sales tax"},
		{" us-ca", "BOOKS", "CA books"},
		{"US-CA", "digital", "US digital"},
		{"US-CA", "food", "CA sales tax"},
		{"US-NY", "", "no tax"},
		{"DE", "books", "DE VAT"},
	}
	for _, c := range cases {
		r, ok := tab.Lookup(c.region, c.code)
		if !ok || r.Name != c.want {
			t.Errorf("Lookup(%q, %q) = %q, %v, want %q", c.region, c.code, r.Name, ok, c.want)
		}
	}
	if _, ok := tab.Lookup("FR", ""); ok {
		t.Error("Lookup(FR) found a rate")
	}
}

func TestSplitExclusive(t *testing.T) {
	r := Rate{BPS: 725}
	net, tax := r.Split(10000)
	if net != 10000 || tax != 725 {
		t.Errorf("Split(100.00) at 7.25%% = %d, %d", net, tax)
	}
	net, tax = r.Split(-2000)
	if net != -2000 || tax != -145 {
		t.Errorf("Split(-20.00) at 7.25%% = %d, %d", net, tax)
	}
}

// Tax rounds half to even, the way the tax authorities' own figures do, so
// halves don't all round up over a month of invoices.
func TestTaxRoundsHalfToEven(t *testing.T) {
	r := Rate{BPS: 500}
	cases := []struct{ amount, want money.Amount }{
		{50, 2},  // 2.5 rounds to 2
		{150, 8}, // 7.5 rounds to 8
		{70, 4},  // 3.5 rounds to 4
		{90, 4},  // 4.5 rounds to 4
	}
	for _, c := range cases {
		if _, got := r.Split(c.amount); got != c.want {
			t.Errorf("5%% of %d = %d, want %d", c.amount, got, c.want)
		}
	}
}

func TestRegions(t *testing.T) {
	if got := table().Regions(); !slices.Equal(got, []string{"DE", "US", "US-CA"}) {
		t.Errorf("Regions = %v", got)
	}
}

func TestRateString(t *testing.T) {
	cases := map[Rate]string{
		{BPS: 825}:                   "8.25%",
		{BPS: 1900, Inclusive: true}: "19% incl.",
		{BPS: 750}:                   "7.5%",
		{BPS: 0}:                     "0%",
	}
	for r, want := range cases {
		if got := r.String(); got != want {
			t.Errorf("%+v = %q, want %q", r, got, want)
		}
	}
}
