// Package tax holds sales tax and VAT rates by region and product tax code,
// and splits an amount into its net part and its tax.
package tax

import (
	"fmt"
	"slices"
	"strings"

	"example.com/billing/money"
)

// Rate is a tax rate.
type Rate struct {
	// Name is what an invoice calls the tax, such as "CA sales tax".
	Name string
	// BPS is the rate in basis points: 825 is 8.25%.
	BPS int64
	// Inclusive means prices already contain the tax, as VAT prices do in
	// the EU. Otherwise the tax is added on top.
	Inclusive bool
}

// String writes the rate as a percentage, such as "8.25%".
func (r Rate) String() string {
	s := fmt.Sprintf("%d.%02d", r.BPS/100, r.BPS%100)
	s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
	if r.Inclusive {
		return s + "% incl."
	}
	return s + "%"
}

// Split divides amount into its net part and its tax under r. For an
// exclusive rate the net part is amount itself, and the tax goes on top.
func (r Rate) Split(amount money.Amount) (net, tax money.Amount) {
	if r.Inclusive {
		net = amount.MulFrac(10000, 10000+r.BPS, money.HalfEven)
		return net, amount - net
	}
	return amount, amount.Percent(r.BPS, money.HalfEven)
}

type key struct {
	region, code string
}

// Table holds the rates billing charges.
type Table struct {
	rates map[key]Rate
}

// NewTable returns an empty table.
func NewTable() *Table { return &Table{rates: make(map[key]Rate)} }

// NormalizeRegion returns the form regions are stored in: "us-ca " is
// "US-CA".
func NormalizeRegion(region string) string {
	return strings.ToUpper(strings.TrimSpace(region))
}

// Set adds the rate for products with tax code in region. A region is a
// country, such as "DE", or a country and a state, such as "US-CA". An
// empty code sets the region's standard rate.
func (t *Table) Set(region, code string, r Rate) {
	t.rates[key{NormalizeRegion(region), strings.ToLower(code)}] = r
}

// Lookup finds the rate for a product with tax code in region, and reports
// whether there is one. A region with no rate of its own for code falls
// back to its country's rate for code, and then to the region's and the
// country's standard rates, in that order.
func (t *Table) Lookup(region, code string) (Rate, bool) {
	for _, k := range candidates(NormalizeRegion(region), strings.ToLower(code)) {
		if r, ok := t.rates[k]; ok {
			return r, true
		}
	}
	return Rate{}, false
}

// candidates lists the keys Lookup tries, in order.
func candidates(region, code string) []key {
	country, _, _ := strings.Cut(region, "-")
	var ks []key
	if code != "" {
		ks = append(ks, key{region, code}, key{country, code})
	}
	ks = append(ks, key{region, ""}, key{country, ""})
	return slices.Compact(ks)
}

// Regions returns the regions that have any rate, sorted.
func (t *Table) Regions() []string {
	var out []string
	for k := range t.rates {
		if !slices.Contains(out, k.region) {
			out = append(out, k.region)
		}
	}
	slices.Sort(out)
	return out
}
