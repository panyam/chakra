// Package csvio reads usage and price lists from CSV, and writes invoices
// out as CSV for finance.
package csvio

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"example.com/billing/catalog"
	"example.com/billing/invoice"
	"example.com/billing/metering"
	"example.com/billing/money"
)

// ErrHeader is returned for a header row missing a column the import needs.
var ErrHeader = errors.New("csvio: header")

// usageColumns are the columns ImportUsage needs.
var usageColumns = []string{"id", "customer", "meter", "qty", "at"}

// ImportUsage reads usage events into s. The first row names the columns
// id, customer, meter, qty and at, in any order and any case; other columns
// are ignored. at is an RFC 3339 time. Blank rows are skipped. It returns
// how many events were new to s; retried events already in s don't count.
func ImportUsage(r io.Reader, s *metering.Store) (int, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrHeader, err)
	}
	col, err := columns(header, usageColumns)
	if err != nil {
		return 0, err
	}
	added := 0
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			return added, nil
		}
		if err != nil {
			return added, fmt.Errorf("csvio: line %d: %w", line, err)
		}
		if blank(rec) {
			continue
		}
		e, err := usageEvent(rec, col)
		if err != nil {
			return added, fmt.Errorf("csvio: line %d: %w", line, err)
		}
		if s.Record(e) {
			added++
		}
	}
}

func usageEvent(rec []string, col map[string]int) (metering.Event, error) {
	get := func(name string) string {
		if i := col[name]; i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	qty, err := strconv.ParseInt(get("qty"), 10, 64)
	if err != nil {
		return metering.Event{}, fmt.Errorf("qty: %w", err)
	}
	at, err := time.Parse(time.RFC3339, get("at"))
	if err != nil {
		return metering.Event{}, fmt.Errorf("at: %w", err)
	}
	e := metering.Event{ID: get("id"), Customer: get("customer"), Meter: get("meter"), Qty: qty, At: at}
	if e.ID == "" || e.Customer == "" || e.Meter == "" {
		return metering.Event{}, errors.New("id, customer and meter can't be empty")
	}
	return e, nil
}

// columns finds each wanted column in header, ignoring case and spaces.
func columns(header, want []string) (map[string]int, error) {
	col := make(map[string]int, len(want))
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, w := range want {
		if _, ok := col[w]; !ok {
			return nil, fmt.Errorf("%w: no %q column", ErrHeader, w)
		}
	}
	return col, nil
}

func blank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

// ImportPrices reads a price list into c: a header row naming the columns
// sku and price, then one row per product, with prices as decimals in cur
// such as "12.50". It returns how many prices it set.
func ImportPrices(r io.Reader, c *catalog.Catalog, cur money.Currency) (int, error) {
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrHeader, err)
	}
	col, err := columns(header, []string{"sku", "price"})
	if err != nil {
		return 0, err
	}
	n := 0
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, fmt.Errorf("csvio: line %d: %w", line, err)
		}
		price, err := money.Parse(rec[col["price"]], cur)
		if err != nil {
			return n, fmt.Errorf("csvio: line %d: %w", line, err)
		}
		if err := c.SetPrice(rec[col["sku"]], price); err != nil {
			return n, fmt.Errorf("csvio: line %d: %w", line, err)
		}
		n++
	}
}

// ExportInvoice writes inv's lines as CSV with the columns sku,
// description, qty, amount, discount, tax and total, and a last row of
// totals. Amounts are plain decimals in the invoice's currency.
func ExportInvoice(w io.Writer, inv *invoice.Invoice) error {
	cw := csv.NewWriter(w)
	cur := inv.Customer.Currency
	dec := func(a money.Amount) string { return money.Decimal(a, cur, false) }
	cw.Write([]string{"sku", "description", "qty", "amount", "discount", "tax", "total"})
	for _, l := range inv.Lines {
		cw.Write([]string{l.SKU, l.Desc, strconv.FormatInt(l.Qty, 10), dec(l.Amount), dec(l.Discount), dec(l.Tax), dec(l.Total())})
	}
	cw.Write([]string{"", "total", "", dec(inv.Subtotal), dec(inv.Discount), dec(inv.Tax), dec(inv.Total)})
	cw.Flush()
	return cw.Error()
}
