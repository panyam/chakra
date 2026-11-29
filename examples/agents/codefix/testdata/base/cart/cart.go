// Package cart holds what a customer is buying.
package cart

import "example.com/shopkit/money"

// Cart is a list of item prices in cents.
type Cart struct {
	Prices []int
}

// Total is what the cart costs. A nil cart costs nothing.
func (c *Cart) Total() int {
	if c == nil {
		return 0
	}
	return money.Sum(c.Prices)
}

// Priciest is the most expensive item's price, and false when the cart is
// empty.
func (c *Cart) Priciest() (int, bool) {
	if c == nil {
		return 0, false
	}
	return money.Max(c.Prices)
}

// Counts is how many items the cart holds at each price.
func (c *Cart) Counts() map[int]int {
	n := map[int]int{}
	if c != nil {
		for _, p := range c.Prices {
			n[p]++
		}
	}
	return n
}
