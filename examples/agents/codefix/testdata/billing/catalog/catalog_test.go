package catalog

import (
	"errors"
	"slices"
	"testing"

	"example.com/billing/pricing"
)

func TestLookupIgnoresCaseAndSpaces(t *testing.T) {
	c, err := New(Product{SKU: "seat-pro", Name: "Pro seat", Interval: Monthly, Price: 1200})
	if err != nil {
		t.Fatal(err)
	}
	for _, sku := range []string{"SEAT-PRO", "seat-pro", "  Seat-Pro "} {
		if p, ok := c.Lookup(sku); !ok || p.Name != "Pro seat" {
			t.Errorf("Lookup(%q) = %v, %v", sku, p, ok)
		}
	}
	if _, ok := c.Lookup("seat"); ok {
		t.Error("Lookup(seat) found something")
	}
}

func TestAddRejects(t *testing.T) {
	c, _ := New(Product{SKU: "A", Price: 1})
	if err := c.Add(Product{SKU: " a ", Price: 2}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate: %v", err)
	}
	bad := []Product{
		{SKU: ""},
		{SKU: "M", Meter: "api"},
		{SKU: "M", Meter: "api", Price: 5, Schedule: &pricing.Schedule{Tiers: []pricing.Tier{{Unit: 1}}}},
		{SKU: "N", Price: -1},
		{SKU: "S", Meter: "api", Schedule: &pricing.Schedule{}},
	}
	for _, p := range bad {
		if err := c.Add(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("Add(%+v) = %v, want ErrInvalid", p, err)
		}
	}
}

func TestSetPrice(t *testing.T) {
	c, _ := New(Product{SKU: "A", Price: 1})
	if err := c.SetPrice("a", 250); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.Lookup("A"); p.Price != 250 {
		t.Errorf("price = %d, want 250", p.Price)
	}
	if err := c.SetPrice("B", 1); !errors.Is(err, ErrUnknown) {
		t.Errorf("SetPrice(B) = %v, want ErrUnknown", err)
	}
}

func TestSKUs(t *testing.T) {
	c, _ := New(Product{SKU: "b"}, Product{SKU: "a"}, Product{SKU: "c"})
	if got := c.SKUs(); !slices.Equal(got, []string{"A", "B", "C"}) {
		t.Errorf("SKUs = %v", got)
	}
	if !(Product{Meter: "api"}).Metered() || (Product{}).Metered() {
		t.Error("Metered is wrong")
	}
	if Monthly.String() != "monthly" || OneTime.String() != "one-time" {
		t.Error("Interval names are wrong")
	}
}
