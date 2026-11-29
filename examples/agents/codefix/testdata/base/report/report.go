// Package report prints a cart's summary line and its breakdown.
package report

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"example.com/shopkit/cart"
	"example.com/shopkit/discount"
)

// Summary is one line: the total after a 10% discount, and the priciest
// item, both in dollars. An empty cart has no priciest item.
func Summary(c *cart.Cart) string {
	total := discount.Apply(c.Total(), 10)
	p, ok := c.Priciest()
	if !ok {
		return fmt.Sprintf("total %s, no items", dollars(total))
	}
	return fmt.Sprintf("total %s, priciest %s", dollars(total), dollars(p))
}

// Breakdown lists how many items the cart holds at each price, cheapest
// first, such as "2 x $1.00, 1 x $2.50".
func Breakdown(c *cart.Cart) string {
	counts := c.Counts()
	prices := slices.Sorted(maps.Keys(counts))
	parts := make([]string, len(prices))
	for i, p := range prices {
		parts[i] = fmt.Sprintf("%d x %s", counts[p], dollars(p))
	}
	return strings.Join(parts, ", ")
}

// dollars prints cents as dollars and cents.
func dollars(cents int) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}
