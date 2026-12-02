package pricing

import (
	"errors"
	"testing"

	"example.com/billing/money"
)

// apiCalls is sold per thousand calls, cheaper the more a customer makes.
var apiCalls = Schedule{Mode: Graduated, Tiers: []Tier{
	{UpTo: 1000, Unit: 40, Per: 1000},
	{UpTo: 10000, Unit: 30, Per: 1000},
	{Unit: 20, Per: 1000},
}}

// seats are sold at one price for the whole team, set by its size.
var seats = Schedule{Mode: Volume, Tiers: []Tier{
	{UpTo: 10, Unit: 1000},
	{UpTo: 50, Unit: 800},
	{Unit: 600},
}}

func price(t *testing.T, s *Schedule, qty int64) money.Amount {
	t.Helper()
	got, err := s.Price(qty)
	if err != nil {
		t.Fatalf("Price(%d): %v", qty, err)
	}
	return got
}

func TestGraduated(t *testing.T) {
	cases := []struct {
		qty  int64
		want money.Amount
	}{
		{0, 0},
		{1000, 40},
		{2500, 85},
		{10000, 310},
		{25000, 610},
	}
	for _, c := range cases {
		if got := price(t, &apiCalls, c.qty); got != c.want {
			t.Errorf("%d calls cost %d, want %d", c.qty, got, c.want)
		}
	}
}

func TestGraduatedRoundsHalfUp(t *testing.T) {
	if got := price(t, &apiCalls, 1250); got != 48 {
		t.Errorf("1250 calls cost %d, want 48 (40 + 7.5 rounded up)", got)
	}
}

func TestVolume(t *testing.T) {
	cases := []struct {
		qty  int64
		want money.Amount
	}{
		{0, 0},
		{3, 3000},
		{11, 8800},
		{60, 36000},
	}
	for _, c := range cases {
		if got := price(t, &seats, c.qty); got != c.want {
			t.Errorf("%d seats cost %d, want %d", c.qty, got, c.want)
		}
	}
}

// A tier's UpTo is the last quantity it covers: ten seats are still priced
// at the first tier.
func TestVolumeTierIncludesItsEnd(t *testing.T) {
	if got := price(t, &seats, 10); got != 10000 {
		t.Errorf("10 seats cost %d, want 10000", got)
	}
	if got := price(t, &seats, 50); got != 40000 {
		t.Errorf("50 seats cost %d, want 40000", got)
	}
}

func TestFlatFee(t *testing.T) {
	s := Schedule{Mode: Graduated, Tiers: []Tier{{UpTo: 100, Flat: 500}, {Unit: 2}}}
	if got := price(t, &s, 50); got != 500 {
		t.Errorf("50 units = %d, want the flat 500", got)
	}
	if got := price(t, &s, 150); got != 600 {
		t.Errorf("150 units = %d, want 600", got)
	}
}

func TestNegativeQuantity(t *testing.T) {
	if _, err := apiCalls.Price(-1); !errors.Is(err, ErrNegative) {
		t.Errorf("Price(-1) error = %v, want ErrNegative", err)
	}
}

func TestValidate(t *testing.T) {
	if err := apiCalls.Validate(); err != nil {
		t.Errorf("apiCalls: %v", err)
	}
	bad := []Schedule{
		{},
		{Tiers: []Tier{{Unit: 1}, {UpTo: 10, Unit: 1}}},
		{Tiers: []Tier{{UpTo: 10}, {UpTo: 5}}},
		{Tiers: []Tier{{Unit: -1}}},
	}
	for i, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrTiers) {
			t.Errorf("schedule %d: error = %v, want ErrTiers", i, err)
		}
	}
}

func TestDescribe(t *testing.T) {
	got := seats.Describe(money.USD)
	want := []string{"1–10: USD 10.00 per 1", "11–50: USD 8.00 per 1", "51+: USD 6.00 per 1"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}
