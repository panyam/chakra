// Package statement renders plain-text documents for customers: an
// account statement from the ledger, and an invoice.
package statement

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"example.com/billing/invoice"
	"example.com/billing/ledger"
	"example.com/billing/money"
)

// labels is what a statement calls each kind of entry.
var labels = map[ledger.Kind]string{
	ledger.Charge:  "Invoice",
	ledger.Payment: "Payment",
	ledger.Refund:  "Refund",
}

// Account writes c's account statement as of now: the entries newest
// first, then the balance, any overdue amounts, and the last payment.
// Dates are in c's time zone.
func Account(w io.Writer, c invoice.Customer, l *ledger.Ledger, now time.Time) error {
	loc := c.Loc()
	cur := l.Currency
	var b strings.Builder
	fmt.Fprintf(&b, "Statement for %s (%s)\n", c.Name, c.ID)
	fmt.Fprintf(&b, "As of %s\n\n", now.In(loc).Format(time.DateOnly))
	entries := l.Entries()
	slices.SortStableFunc(entries, func(x, y ledger.Entry) int { return y.At.Compare(x.At) })
	for _, e := range entries {
		fmt.Fprintf(&b, "%s  %-8s %-14s %16s\n", e.At.In(loc).Format(time.DateOnly), labels[e.Kind], e.Invoice, money.Format(e.Amount, cur))
	}
	fmt.Fprintf(&b, "\n%-35s %16s\n", "Balance", money.Format(l.Balance(), cur))
	aging := l.Aging(now)
	names := [4]string{"Overdue under 30 days", "Overdue 30-59 days", "Overdue 60-89 days", "Overdue 90+ days"}
	for i, a := range aging {
		if a != 0 {
			fmt.Fprintf(&b, "%-35s %16s\n", names[i], money.Format(a, cur))
		}
	}
	if p, ok := l.LastPayment(); ok {
		fmt.Fprintf(&b, "Last payment %s on %s\n", money.Format(-p.Amount, cur), p.At.In(loc).Format(time.DateOnly))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// Invoice writes inv as text: a header, one row per line, and the totals.
func Invoice(w io.Writer, inv *invoice.Invoice) error {
	c := inv.Customer
	loc := c.Loc()
	cur := c.Currency
	var b strings.Builder
	fmt.Fprintf(&b, "Invoice %s for %s\n", inv.Number, c.Name)
	fmt.Fprintf(&b, "Period %s, issued %s, due %s\n\n", inv.Period, inv.Issued.In(loc).Format(time.DateOnly), inv.Due.In(loc).Format(time.DateOnly))
	for _, l := range inv.Lines {
		fmt.Fprintf(&b, "%-36s %6d %16s\n", l.Desc, l.Qty, money.Format(l.Amount, cur))
		if l.Discount != 0 {
			fmt.Fprintf(&b, "%-36s %6s %16s\n", "  discount", "", money.Format(-l.Discount, cur))
		}
	}
	b.WriteString("\n")
	row := func(name string, a money.Amount) { fmt.Fprintf(&b, "%-43s %16s\n", name, money.Format(a, cur)) }
	row("Subtotal", inv.Subtotal)
	if inv.Discount != 0 {
		row("Discount", -inv.Discount)
	}
	row("Tax", inv.Tax)
	row("Total", inv.Total)
	_, err := io.WriteString(w, b.String())
	return err
}
