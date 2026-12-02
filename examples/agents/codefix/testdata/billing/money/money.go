// Package money holds amounts in a currency's minor unit, such as cents, and
// the rounding rules the other packages use whenever they divide one.
package money

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Amount is a sum of money in the minor unit of its currency: cents for
// USD, yen for JPY.
type Amount int64

// Currency is an ISO 4217 currency code.
type Currency string

// The currencies billing knows the minor units of.
const (
	USD Currency = "USD"
	EUR Currency = "EUR"
	GBP Currency = "GBP"
	JPY Currency = "JPY"
)

// exponents is how many minor-unit digits each currency has.
var exponents = map[Currency]int{USD: 2, EUR: 2, GBP: 2, JPY: 0}

// Exponent returns how many digits c has after the decimal point. A
// currency billing doesn't know has two.
func (c Currency) Exponent() int {
	if e, ok := exponents[c]; ok {
		return e
	}
	return 2
}

// Rounding says which way to round a quotient that isn't whole.
type Rounding int

const (
	// HalfUp rounds to the nearest whole number, and a half away from zero.
	HalfUp Rounding = iota
	// HalfEven rounds to the nearest whole number, and a half to the even
	// neighbour, so halves don't all push the same way.
	HalfEven
	// Down drops the fraction, rounding toward zero.
	Down
)

// String names the mode.
func (r Rounding) String() string {
	switch r {
	case HalfUp:
		return "half-up"
	case HalfEven:
		return "half-even"
	case Down:
		return "down"
	}
	return fmt.Sprintf("Rounding(%d)", int(r))
}

// Div returns n/d rounded by mode. d must be positive; n may be negative.
func Div(n, d int64, mode Rounding) int64 {
	if d <= 0 {
		panic("money: Div by a divisor that isn't positive")
	}
	q, r := n/d, n%d
	if r == 0 || mode == Down {
		return q
	}
	sign := int64(1)
	if n < 0 {
		sign = -1
	}
	twice := 2 * abs(r)
	switch {
	case twice > d:
		q += sign
	case twice == d && (mode == HalfUp || q%2 != 0):
		q += sign
	}
	return q
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// MulFrac returns a*num/den, rounded by mode.
func (a Amount) MulFrac(num, den int64, mode Rounding) Amount {
	return Amount(Div(int64(a)*num, den, mode))
}

// Percent returns bps basis points of a, rounded by mode. 100 basis points
// are one percent.
func (a Amount) Percent(bps int64, mode Rounding) Amount {
	return a.MulFrac(bps, 10000, mode)
}

// Sum adds amounts.
func Sum(xs ...Amount) Amount {
	var total Amount
	for _, x := range xs {
		total += x
	}
	return total
}

// Allocate splits total into parts in proportion to weights, so that the
// parts add up to total exactly. Each part first gets its share rounded
// down. The minor units left over go one each to the parts with the largest
// remainders, and the earlier part wins a tie. Weights and total must not be
// negative. All-zero weights give all-zero parts.
func Allocate(total Amount, weights []Amount) []Amount {
	parts := make([]Amount, len(weights))
	var sum int64
	for _, w := range weights {
		sum += int64(w)
	}
	if sum == 0 {
		return parts
	}
	type remainder struct {
		i int
		r int64
	}
	rems := make([]remainder, len(weights))
	var given Amount
	for i, w := range weights {
		n := int64(total) * int64(w)
		parts[i] = Amount(n / sum)
		rems[i] = remainder{i, n % sum}
		given += parts[i]
	}
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].r > rems[b].r })
	for k := 0; given < total; k++ {
		parts[rems[k].i]++
		given++
	}
	return parts
}

// Format writes a with its currency code and the currency's number of
// decimals, grouping thousands: "USD 1,234.56", "USD -0.50", "JPY 1,200".
func Format(a Amount, c Currency) string {
	return string(c) + " " + Decimal(a, c, true)
}

// Decimal writes a as a plain decimal number in c, such as "-1234.56".
// With group set, thousands are separated by commas.
func Decimal(a Amount, c Currency, group bool) string {
	n := int64(a)
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	exp := c.Exponent()
	unit := pow10(exp)
	whole := strconv.FormatInt(n/unit, 10)
	if group {
		whole = groupThousands(whole)
	}
	if exp == 0 {
		return sign + whole
	}
	return fmt.Sprintf("%s%s.%0*d", sign, whole, exp, n%unit)
}

// groupThousands puts a comma between each group of three digits, counting
// from the right.
func groupThousands(digits string) string {
	var b strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func pow10(n int) int64 {
	p := int64(1)
	for range n {
		p *= 10
	}
	return p
}

// ErrSyntax is returned by Parse for text that isn't an amount.
var ErrSyntax = errors.New("money: not an amount")

// Parse reads a decimal amount in c, such as "12.5", "-0.75" or "1,200.00",
// into minor units. Commas are ignored. More decimals than the currency has
// is an error, since the amount can't be held exactly.
func Parse(s string, c Currency) (Amount, error) {
	text := strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	neg := strings.HasPrefix(text, "-")
	text = strings.TrimPrefix(text, "-")
	whole, frac, _ := strings.Cut(text, ".")
	exp := c.Exponent()
	if whole == "" && frac == "" || len(frac) > exp {
		return 0, fmt.Errorf("%w: %q", ErrSyntax, s)
	}
	frac += strings.Repeat("0", exp-len(frac))
	w, err := parseDigits(whole)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", ErrSyntax, s)
	}
	f, err := parseDigits(frac)
	if err != nil {
		return 0, fmt.Errorf("%w: %q", ErrSyntax, s)
	}
	n := w*pow10(exp) + f
	if neg {
		n = -n
	}
	return Amount(n), nil
}

// parseDigits reads a run of decimal digits. An empty run is zero.
func parseDigits(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, ErrSyntax
		}
	}
	return strconv.ParseInt(s, 10, 64)
}
