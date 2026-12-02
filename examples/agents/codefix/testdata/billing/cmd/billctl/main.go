// Command billctl is the operators' tool: it quotes usage prices, shows tax
// rates, reprices v1 discounts, and reports how old an account's invoices
// are.
//
//	billctl quote <calls>
//	billctl rate <region> [code]
//	billctl reprice <amount> <percent>
//	billctl age <issued> <now>
//	billctl v1due <period-end> <terms-days>
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"example.com/billing/calendar"
	"example.com/billing/invoice"
	"example.com/billing/money"
	"example.com/billing/pricing"
	"example.com/billing/promo"
	"example.com/billing/tax"
)

// apiCalls is the published price of API calls.
var apiCalls = &pricing.Schedule{Mode: pricing.Graduated, Tiers: []pricing.Tier{
	{UpTo: 1000, Unit: 40, Per: 1000},
	{UpTo: 10000, Unit: 30, Per: 1000},
	{Unit: 20, Per: 1000},
}}

// rates are the rates billctl knows.
func rates() *tax.Table {
	t := tax.NewTable()
	t.Set("US-CA", "", tax.Rate{Name: "CA sales tax", BPS: 725})
	t.Set("US-CA", "books", tax.Rate{Name: "CA books", BPS: 0})
	t.Set("DE", "", tax.Rate{Name: "DE VAT", BPS: 1900, Inclusive: true})
	return t
}

var errUsage = errors.New("usage: billctl quote|rate|reprice|age|v1due ...")

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "billctl:", err)
		os.Exit(1)
	}
}

func run(args []string, w io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "quote":
		if len(rest) != 1 {
			return errUsage
		}
		n, err := strconv.ParseInt(rest[0], 10, 64)
		if err != nil {
			return err
		}
		price, err := apiCalls.Price(n)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, money.Format(price, money.USD))
	case "rate":
		if len(rest) < 1 {
			return errUsage
		}
		code := ""
		if len(rest) > 1 {
			code = rest[1]
		}
		r, ok := rates().Lookup(rest[0], code)
		if !ok {
			return fmt.Errorf("no rate for %s", rest[0])
		}
		fmt.Fprintf(w, "%s %s\n", r.Name, r)
	case "reprice":
		if len(rest) != 2 {
			return errUsage
		}
		amount, err := money.Parse(rest[0], money.USD)
		if err != nil {
			return err
		}
		// A percent read as a two-decimal amount is in basis points:
		// "15" is 1500, and "7.5" is 750.
		pct, err := money.Parse(rest[1], money.USD)
		if err != nil {
			return err
		}
		fmt.Fprintln(w, money.Format(promo.ApplyPercent(amount, int64(pct)), money.USD))
	case "age":
		if len(rest) != 2 {
			return errUsage
		}
		from, err1 := time.Parse(time.DateOnly, rest[0])
		to, err2 := time.Parse(time.DateOnly, rest[1])
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		fmt.Fprintf(w, "%d days\n", calendar.DaysBetween(from, to))
	case "v1due":
		if len(rest) != 2 {
			return errUsage
		}
		end, err := time.Parse(time.DateOnly, rest[0])
		if err != nil {
			return err
		}
		days, err := strconv.Atoi(rest[1])
		if err != nil {
			return err
		}
		due := invoice.DueDate(calendar.Period{Start: end.AddDate(0, -1, 0), End: end}, days)
		fmt.Fprintln(w, due.Format(time.DateOnly))
	default:
		return errUsage
	}
	return nil
}
