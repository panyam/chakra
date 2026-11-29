package report

import (
	"testing"

	"example.com/shopkit/cart"
)

func TestSummary(t *testing.T) {
	c := &cart.Cart{Prices: []int{705, 300}}
	want := "total $9.04, priciest $7.05"
	if got := Summary(c); got != want {
		t.Fatalf("Summary = %q, want %q", got, want)
	}
}

func TestSummaryOfAnEmptyCart(t *testing.T) {
	want := "total $0.00, no items"
	if got := Summary(&cart.Cart{}); got != want {
		t.Fatalf("Summary = %q, want %q", got, want)
	}
}

func TestSummaryWithAFreeItem(t *testing.T) {
	c := &cart.Cart{Prices: []int{705, 0, 300}}
	want := "total $9.04, priciest $7.05"
	if got := Summary(c); got != want {
		t.Fatalf("Summary = %q, want %q", got, want)
	}
}

func TestBreakdown(t *testing.T) {
	c := &cart.Cart{Prices: []int{250, 100, 100}}
	want := "2 x $1.00, 1 x $2.50"
	if got := Breakdown(c); got != want {
		t.Fatalf("Breakdown = %q, want %q", got, want)
	}
}
