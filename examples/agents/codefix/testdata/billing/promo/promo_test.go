package promo

import (
	"errors"
	"slices"
	"testing"
	"time"
	_ "time/tzdata"

	"example.com/billing/calendar"
	"example.com/billing/money"
)

func TestPercentCoupon(t *testing.T) {
	c := &Coupon{Code: "SAVE15", Kind: Percent, BPS: 1500}
	got := Discounts([]Line{{ID: 0, SKU: "A", Amount: 3333}}, []*Coupon{c})
	if got[0] != 500 {
		t.Errorf("15%% of 33.33 = %d, want 500", got[0])
	}
}

func TestFixedCouponSpreadsAndCaps(t *testing.T) {
	c := &Coupon{Code: "TENOFF", Kind: Fixed, Off: 1000}
	got := Discounts([]Line{{ID: 0, Amount: 3000}, {ID: 1, Amount: 1000}}, []*Coupon{c})
	if !slices.Equal(got, []money.Amount{750, 250}) {
		t.Errorf("Discounts = %v, want [750 250]", got)
	}
	got = Discounts([]Line{{ID: 0, Amount: 400}}, []*Coupon{c})
	if got[0] != 400 {
		t.Errorf("a fixed coupon took %d off a 4.00 line", got[0])
	}
}

// Percent coupons come off first, and fixed amounts after them, whatever
// order the customer typed the codes in.
func TestPercentBeforeFixed(t *testing.T) {
	pct := &Coupon{Code: "SAVE10", Kind: Percent, BPS: 1000}
	fixed := &Coupon{Code: "FIVEOFF", Kind: Fixed, Off: 500}
	lines := []Line{{ID: 0, SKU: "A", Amount: 10000}}
	for _, order := range [][]*Coupon{{pct, fixed}, {fixed, pct}} {
		if got := Discounts(lines, order); got[0] != 1500 {
			t.Errorf("SAVE10 and FIVEOFF on 100.00 took %d off, want 1500", got[0])
		}
	}
}

func TestLimitedCoupon(t *testing.T) {
	c := &Coupon{Code: "BOOKS20", Kind: Percent, BPS: 2000, SKUs: []string{"book"}}
	lines := []Line{{ID: 0, SKU: "LAPTOP", Amount: 100000}, {ID: 1, SKU: "BOOK", Amount: 2000}}
	got := Discounts(lines, []*Coupon{c})
	if !slices.Equal(got, []money.Amount{0, 400}) {
		t.Errorf("Discounts = %v, want [0 400]", got)
	}
}

func TestApplicableKeepsOrder(t *testing.T) {
	c := &Coupon{SKUs: []string{"B", "C"}}
	lines := []Line{{ID: 0, SKU: "A"}, {ID: 1, SKU: "B"}, {ID: 2, SKU: "C"}}
	got := c.Applicable(lines)
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 {
		t.Errorf("Applicable = %v", got)
	}
}

// A coupon works through its last day in the customer's own time zone.
func TestLastDayCounts(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	c := &Coupon{LastDay: calendar.Date{Year: 2026, Month: time.March, Day: 31}}
	lastEvening := time.Date(2026, 3, 31, 23, 30, 0, 0, la)
	if !c.ValidAt(lastEvening, la) {
		t.Error("the coupon doesn't work on the evening of its last day")
	}
	if c.ValidAt(time.Date(2026, 4, 1, 0, 30, 0, 0, la), la) {
		t.Error("the coupon still works the day after its last day")
	}
	if !(&Coupon{}).ValidAt(time.Now(), la) {
		t.Error("a coupon with no last day expired")
	}
}

func TestRedeem(t *testing.T) {
	b := NewBook(
		Coupon{Code: "once", Kind: Fixed, Off: 100, MaxUses: 1},
		Coupon{Code: "OLD", Kind: Fixed, Off: 100, LastDay: calendar.Date{Year: 2025, Month: time.December, Day: 31}},
	)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if _, err := b.Redeem(" Once", now, time.UTC); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Redeem("ONCE", now, time.UTC); !errors.Is(err, ErrUsedUp) {
		t.Errorf("second use: %v, want ErrUsedUp", err)
	}
	if _, err := b.Redeem("old", now, time.UTC); !errors.Is(err, ErrExpired) {
		t.Errorf("expired: %v, want ErrExpired", err)
	}
	if _, err := b.Redeem("nope", now, time.UTC); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown: %v, want ErrUnknown", err)
	}
	if b.Uses("once") != 1 {
		t.Errorf("Uses = %d, want 1", b.Uses("once"))
	}
}

// billctl's reprice output has to match v1 exports, which dropped
// fractions of a cent from percent discounts.
func TestApplyPercentMatchesV1(t *testing.T) {
	if got := ApplyPercent(3333, 1500); got != 2834 {
		t.Errorf("ApplyPercent(33.33, 15%%) = %d, want 2834", got)
	}
	if got := ApplyFixed(300, 500); got != 0 {
		t.Errorf("ApplyFixed went below zero: %d", got)
	}
}
