// Package catalog lists the products customers can buy, by SKU.
package catalog

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"example.com/billing/metering"
	"example.com/billing/money"
	"example.com/billing/pricing"
)

// Interval is how often a product bills.
type Interval int

const (
	// OneTime bills once, in the period the subscription starts.
	OneTime Interval = iota
	// Monthly bills every monthly period.
	Monthly
)

// String names the interval.
func (i Interval) String() string {
	if i == Monthly {
		return "monthly"
	}
	return "one-time"
}

// Product is something a customer can buy.
type Product struct {
	SKU      string
	Name     string
	Interval Interval
	// Price is the price of one unit for one interval. A metered product
	// leaves it zero and prices its usage with Schedule.
	Price money.Amount
	// Meter is the usage meter a metered product bills, and Agg is how the
	// meter's events add up over a period.
	Meter    string
	Agg      metering.Agg
	Schedule *pricing.Schedule
	// TaxCode picks a reduced or zero rate in the tax table, such as
	// "books". Empty means the standard rate.
	TaxCode string
}

// Metered reports whether p bills by usage.
func (p Product) Metered() bool { return p.Meter != "" }

// Errors from the catalog.
var (
	ErrDuplicate = errors.New("catalog: duplicate SKU")
	ErrUnknown   = errors.New("catalog: unknown SKU")
	ErrInvalid   = errors.New("catalog: invalid product")
)

// Catalog maps SKUs to products. SKUs match without regard to case or
// surrounding spaces.
type Catalog struct {
	products map[string]Product
}

// New returns a catalog holding ps.
func New(ps ...Product) (*Catalog, error) {
	c := &Catalog{products: make(map[string]Product)}
	for _, p := range ps {
		if err := c.Add(p); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// NormalizeSKU returns the form SKUs are stored and looked up in.
func NormalizeSKU(sku string) string {
	return strings.ToUpper(strings.TrimSpace(sku))
}

// Add puts p in the catalog.
func (c *Catalog) Add(p Product) error {
	p.SKU = NormalizeSKU(p.SKU)
	if err := validate(p); err != nil {
		return err
	}
	if _, ok := c.products[p.SKU]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicate, p.SKU)
	}
	c.products[p.SKU] = p
	return nil
}

func validate(p Product) error {
	switch {
	case p.SKU == "":
		return fmt.Errorf("%w: no SKU", ErrInvalid)
	case p.Metered() && p.Schedule == nil:
		return fmt.Errorf("%w: %s is metered with no schedule", ErrInvalid, p.SKU)
	case p.Metered() && p.Price != 0:
		return fmt.Errorf("%w: %s is metered and has a unit price", ErrInvalid, p.SKU)
	case p.Price < 0:
		return fmt.Errorf("%w: %s has a negative price", ErrInvalid, p.SKU)
	}
	if p.Schedule != nil {
		if err := p.Schedule.Validate(); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalid, p.SKU, err)
		}
	}
	return nil
}

// Lookup finds the product with sku.
func (c *Catalog) Lookup(sku string) (Product, bool) {
	p, ok := c.products[NormalizeSKU(sku)]
	return p, ok
}

// SetPrice changes the unit price of the product with sku, as a price list
// import does.
func (c *Catalog) SetPrice(sku string, price money.Amount) error {
	key := NormalizeSKU(sku)
	p, ok := c.products[key]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknown, key)
	}
	p.Price = price
	if err := validate(p); err != nil {
		return err
	}
	c.products[key] = p
	return nil
}

// SKUs returns every SKU in the catalog, sorted.
func (c *Catalog) SKUs() []string {
	out := make([]string, 0, len(c.products))
	for sku := range c.products {
		out = append(out, sku)
	}
	slices.Sort(out)
	return out
}
