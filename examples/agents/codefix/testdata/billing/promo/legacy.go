package promo

import "example.com/billing/money"

// ApplyPercent takes bps basis points off amount and returns what is left.
// It drops any fraction of a cent from the discount.
//
// Deprecated: v1 computed discounts this way, and billctl's reprice command
// still uses it so that its output matches v1 exports line for line.
// Invoices use Discounts.
func ApplyPercent(amount money.Amount, bps int64) money.Amount {
	return amount - amount.Percent(bps, money.Down)
}

// ApplyFixed takes off from amount, but never below zero.
//
// Deprecated: see ApplyPercent.
func ApplyFixed(amount, off money.Amount) money.Amount {
	return max(amount-off, 0)
}
