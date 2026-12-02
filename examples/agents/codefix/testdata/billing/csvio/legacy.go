package csvio

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"

	"example.com/billing/catalog"
	"example.com/billing/money"
)

// ImportLegacyPrices reads a v1 price list: one "sku;price" row per
// product with no header, where the price is in whole cents and may end in
// "c", such as "1250c".
//
// Deprecated: billctl's v1 migration is its only caller. Use ImportPrices.
func ImportLegacyPrices(r io.Reader, c *catalog.Catalog) (int, error) {
	sc := bufio.NewScanner(r)
	n := 0
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		sku, raw, ok := strings.Cut(text, ";")
		if !ok {
			return n, fmt.Errorf("csvio: v1 line %d: no ';'", line)
		}
		price, err := parseCents(raw)
		if err != nil {
			return n, fmt.Errorf("csvio: v1 line %d: %w", line, err)
		}
		if err := c.SetPrice(sku, price); err != nil {
			return n, fmt.Errorf("csvio: v1 line %d: %w", line, err)
		}
		n++
	}
	return n, sc.Err()
}

// parseCents reads a v1 price. v1 wrote "12.5" for 12 dollars and 5
// cents in some old files, so a decimal point is read as a separator
// between dollars and cents, not as a fraction.
func parseCents(s string) (money.Amount, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "c")
	if dollars, cents, ok := strings.Cut(s, "."); ok {
		d, err := strconv.ParseInt(dollars, 10, 64)
		if err != nil {
			return 0, err
		}
		c, err := strconv.ParseInt(cents, 10, 64)
		if err != nil {
			return 0, err
		}
		return money.Amount(d*100 + c), nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return money.Amount(n), err
}
