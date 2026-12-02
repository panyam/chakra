package money

import (
	"errors"
	"testing"
)

func TestDiv(t *testing.T) {
	cases := []struct {
		n, d int64
		mode Rounding
		want int64
	}{
		{10, 4, HalfUp, 3},
		{10, 4, HalfEven, 2},
		{14, 4, HalfEven, 4},
		{11, 4, HalfEven, 3},
		{9, 4, HalfUp, 2},
		{19, 10, Down, 1},
		{-19, 10, Down, -1},
		{20, 10, HalfUp, 2},
	}
	for _, c := range cases {
		if got := Div(c.n, c.d, c.mode); got != c.want {
			t.Errorf("Div(%d, %d, %v) = %d, want %d", c.n, c.d, c.mode, got, c.want)
		}
	}
}

func TestPercent(t *testing.T) {
	if got := Amount(1999).Percent(1000, HalfUp); got != 200 {
		t.Errorf("10%% of 19.99 = %d, want 200", got)
	}
	if got := Amount(1999).Percent(1000, Down); got != 199 {
		t.Errorf("10%% of 19.99 rounded down = %d, want 199", got)
	}
}

func TestAllocateAddsUp(t *testing.T) {
	for _, total := range []Amount{0, 1, 99, 100, 1001} {
		parts := Allocate(total, []Amount{333, 333, 334})
		if got := Sum(parts...); got != total {
			t.Errorf("Allocate(%d) parts %v add up to %d", total, parts, got)
		}
	}
}

func TestAllocateEqualWeights(t *testing.T) {
	got := Allocate(100, []Amount{1, 1, 1})
	want := []Amount{34, 33, 33}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Allocate(100, 1:1:1) = %v, want %v", got, want)
		}
	}
}

func TestAllocateZeroWeights(t *testing.T) {
	for _, p := range Allocate(500, []Amount{0, 0}) {
		if p != 0 {
			t.Fatalf("zero weights got a part of %d", p)
		}
	}
}

func TestFormat(t *testing.T) {
	cases := []struct {
		a    Amount
		c    Currency
		want string
	}{
		{123456, USD, "USD 1,234.56"},
		{5, USD, "USD 0.05"},
		{-50, USD, "USD -0.50"},
		{100000000, EUR, "EUR 1,000,000.00"},
		{1200, JPY, "JPY 1,200"},
		{12345, "CHF", "CHF 123.45"},
	}
	for _, c := range cases {
		if got := Format(c.a, c.c); got != c.want {
			t.Errorf("Format(%d, %s) = %q, want %q", c.a, c.c, got, c.want)
		}
	}
}

func TestDecimal(t *testing.T) {
	if got := Decimal(123456, USD, false); got != "1234.56" {
		t.Errorf("Decimal = %q", got)
	}
	if got := Decimal(-7, USD, false); got != "-0.07" {
		t.Errorf("Decimal(-7) = %q", got)
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		s    string
		c    Currency
		want Amount
	}{
		{"12.50", USD, 1250},
		{"1,200.00", USD, 120000},
		{"-0.75", USD, -75},
		{"7", USD, 700},
		{" 3.10 ", EUR, 310},
		{"1200", JPY, 1200},
	}
	for _, c := range cases {
		got, err := Parse(c.s, c.c)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q, %s) = %d, %v, want %d", c.s, c.c, got, err, c.want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, s := range []string{"", "abc", "1.234", "1.2.3", "--1"} {
		if _, err := Parse(s, USD); !errors.Is(err, ErrSyntax) {
			t.Errorf("Parse(%q) error = %v, want ErrSyntax", s, err)
		}
	}
	if _, err := Parse("12.5", JPY); !errors.Is(err, ErrSyntax) {
		t.Errorf("Parse(12.5, JPY) should fail: yen has no decimals")
	}
}
