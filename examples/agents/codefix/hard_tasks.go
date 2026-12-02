package codefix

// hardTasks are the hard ladder's (#455). Each one brings a bug into
// testdata/billing, a module of 14 packages and about 2,200 lines. Haiku
// fixes 0.88 of bugs there that are far from the symptom, behind a
// misleading report, or seen only at run time, since search_files finds
// them. It misses fixes that have to reach several files, and reports
// with more than one bug. Two drafts of 48 tasks went to Haiku's bare step
// three times each. These are the 10 it fixed in some runs and the 5 it
// fixed in none. Three tasks it missed only by calling a tool that doesn't
// exist are left out.
var hardTasks = []task{
	// A change that has to reach three or more files.
	{
		name:   "no-tax-rate",
		module: "billing",
		report: "An invoice for a customer in France, where we have no tax rate set up, goes out with no tax on it. Building it should fail with invoice.ErrNoTaxRate.",
		bug:    noTaxRateBug,
	},
	{
		name:   "lookup-ignored",
		module: "billing",
		report: "A region with no tax rate set up is now treated as tax-free instead of being rejected.",
		bug: []edit{
			{"invoice/invoice.go", "\t\trate, ok := b.Taxes.Lookup(c.Region, l.TaxCode)\n\t\tif !ok {\n\t\t\treturn fmt.Errorf(\"%w: %s %q\", ErrNoTaxRate, c.Region, l.TaxCode)\n\t\t}\n", "\t\trate, _ := b.Taxes.Lookup(c.Region, l.TaxCode)\n"},
			{"cmd/billctl/main.go", "\t\tr, ok := rates().Lookup(rest[0], code)\n\t\tif !ok {\n\t\t\treturn fmt.Errorf(\"no rate for %s\", rest[0])\n\t\t}\n", "\t\tr, _ := rates().Lookup(rest[0], code)\n"},
		},
	},
	{
		name:   "negative-qty",
		module: "billing",
		report: "A usage correction that takes acme's API calls for March below zero gives an invoice with no usage charge and no error. Building it should fail with pricing.ErrNegative.",
		bug:    negativeQtyBug,
	},
	{
		name:   "price-err-lost",
		module: "billing",
		report: "Negative usage quantities are priced at zero now instead of being rejected.",
		bug: []edit{
			{"invoice/invoice.go", "\t\tamount, err := prod.Schedule.Price(line.Qty)\n\t\tif err != nil {\n\t\t\treturn nil, err\n\t\t}\n", "\t\tamount, _ := prod.Schedule.Price(line.Qty)\n"},
			{"cmd/billctl/main.go", "\t\tprice, err := apiCalls.Price(n)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n", "\t\tprice, _ := apiCalls.Price(n)\n"},
		},
	},
	{
		name:   "percent-unit",
		module: "billing",
		report: "California sales tax now comes out at 7% instead of 7.25%, and a 15% coupon takes far more than 15% off.",
		bug: []edit{
			{"money/money.go", "// Percent returns bps basis points of a, rounded by mode. 100 basis points\n// are one percent.\nfunc (a Amount) Percent(bps int64, mode Rounding) Amount {\n\treturn a.MulFrac(bps, 10000, mode)", "// Percent returns pct percent of a, rounded by mode.\nfunc (a Amount) Percent(pct int64, mode Rounding) Amount {\n\treturn a.MulFrac(pct, 100, mode)"},
			{"tax/tax.go", "return amount, amount.Percent(r.BPS, money.HalfEven)", "return amount, amount.Percent(r.BPS/100, money.HalfEven)"},
		},
	},
	// Two or three bugs behind one report, in different packages.
	{
		name:   "seat-upgrade",
		module: "billing",
		report: "Going from 5 to 8 seats on March 16 gave an invoice far higher than it should be, and the line for the new seats says 5 seats.",
		bug: []edit{
			{"invoice/invoice.go", "Qty: s.Change.Qty, Amount: ch.Charge()", "Qty: s.Qty, Amount: ch.Charge()"},
			{"proration/proration.go", "return Left(c.Period, c.At).Of(-c.OldPrice)", "return Left(c.Period, c.At).Of(c.OldPrice)"},
		},
	},
	{
		name:   "cent-low-three",
		module: "billing",
		report: "Since the last release, a few invoice lines and the tax on them come out a cent lower than they used to.",
		bug: []edit{
			{"pricing/pricing.go", "money.Div(units*int64(t.Unit), t.per(), money.HalfUp)", "money.Div(units*int64(t.Unit), t.per(), money.Down)"},
			{"proration/proration.go", "return a.MulFrac(f.Num, f.Den, money.HalfUp)", "return a * money.Amount(f.Num) / money.Amount(f.Den)"},
			{"tax/tax.go", "return amount, amount.Percent(r.BPS, money.HalfEven)", "return amount, amount.Percent(r.BPS, money.Down)"},
		},
	},
	{
		name:   "trim-cleanup",
		module: "billing",
		report: "Since last week's input cleanup, a value typed with a leading or trailing space no longer matches anything.",
		bug: []edit{
			{"catalog/catalog.go", "return strings.ToUpper(strings.TrimSpace(sku))", "return strings.ToUpper(sku)"},
			{"tax/tax.go", "return strings.ToUpper(strings.TrimSpace(region))", "return strings.ToUpper(region)"},
			{"promo/promo.go", "c, ok := b.coupons[strings.ToUpper(strings.TrimSpace(code))]\n\tswitch", "c, ok := b.coupons[strings.ToUpper(code)]\n\tswitch"},
		},
	},
	{
		name:   "usage-two",
		module: "billing",
		report: "Acme's March invoice export bills API calls logged at midnight on April 1, and globex's usage from the same import file is missing.",
		bug: []edit{
			{"calendar/calendar.go", "return !t.Before(p.Start) && t.Before(p.End)", "return !t.Before(p.Start) && !t.After(p.End)"},
			{"metering/metering.go", "k := eventKey{customer: e.Customer, id: e.ID}", "k := eventKey{id: e.ID}"},
		},
	},
	{
		name:   "percent-mode",
		module: "billing",
		report: "A 15% coupon on a USD 33.33 order takes off USD 4.99, the way v1's reprice did. It should take off USD 5.00.",
		bug:    []edit{{"money/money.go", "return a.MulFrac(bps, 10000, mode)", "return a.MulFrac(bps, 10000, Down)"}},
	},
	// Both, or a decoy pinned by a test with the cause elsewhere.
	{
		name:   "upgrade-three",
		module: "billing",
		report: "Going from 5 to 8 seats on March 16 gave a wrong invoice: the line for the new seats says 5 seats, and the credit for the old seats is wrong.",
		bug: []edit{
			{"invoice/invoice.go", "Qty: s.Change.Qty, Amount: ch.Charge()", "Qty: s.Qty, Amount: ch.Charge()"},
			{"proration/proration.go", "return Left(c.Period, c.At).Of(-c.OldPrice)", "return Left(c.Period, c.At).Of(c.OldPrice)"},
			{"money/money.go", "\ttwice := 2 * abs(r)", "\ttwice := 2 * r"},
		},
	},
	{
		name:   "refund-three",
		module: "billing",
		report: "After we refunded USD 20.00 to acme, their statement is wrong in more than one way: for a start, the refund is listed as a payment and the balance went down instead of up.",
		bug: []edit{
			{"ledger/ledger.go", "Kind: Refund, Invoice: number, Amount: amount}", "Kind: Refund, Invoice: number, Amount: -amount}"},
			{"statement/statement.go", "ledger.Refund:  \"Refund\",", "ledger.Refund:  \"Payment\","},
			{"statement/statement.go", "return y.At.Compare(x.At)", "return x.At.Compare(y.At)"},
		},
	},
	{
		name:   "setprice-copy",
		module: "billing",
		report: "After importing the new price list, the seat's price hasn't changed at all.",
		bug: []edit{
			{"catalog/catalog.go", "\tif err := validate(p); err != nil {\n\t\treturn err\n\t}\n\tc.products[key] = p\n\treturn nil\n}\n\n// SKUs", "\tif err := validate(p); err != nil {\n\t\treturn err\n\t}\n\treturn nil\n}\n\n// SKUs"},
			{"money/money.go", "\tfrac += strings.Repeat(\"0\", exp-len(frac))", "\tfrac = strings.Repeat(\"0\", exp-len(frac)) + frac"},
		},
	},
	{
		name:   "coupon-two",
		module: "billing",
		report: "An order with both BOOKS20 and FIVEOFF gives the seats none of the USD 5.00 off, and the handbook gets far more than its share.",
		bug: []edit{
			{"promo/promo.go", "\tout := make([]Line, 0, len(lines))", "\tout := lines[:0]"},
			{"money/money.go", "\t\tparts[rems[k].i]++", "\t\tparts[k]++"},
		},
	},
	{
		name:   "parse-price",
		module: "billing",
		report: "After importing the new price list, a seat costs USD 12.05. The file says 12.5.",
		bug:    []edit{{"money/money.go", "\tfrac += strings.Repeat(\"0\", exp-len(frac))", "\tfrac = strings.Repeat(\"0\", exp-len(frac)) + frac"}},
	},
}

// noTaxRateBug makes tax.Lookup return the zero Rate for a region it has
// no rate for, instead of reporting there is none. The tests expect
// (Rate, bool), so the fix changes tax, invoice and billctl.
var noTaxRateBug = []edit{
	{"tax/tax.go", "// Lookup finds the rate for a product with tax code in region, and reports\n// whether there is one.", "// Lookup finds the rate for a product with tax code in region. With no\n// rate at all it returns the zero Rate."},
	{"tax/tax.go", "func (t *Table) Lookup(region, code string) (Rate, bool) {", "func (t *Table) Lookup(region, code string) Rate {"},
	{"tax/tax.go", "\t\t\treturn r, true\n", "\t\t\treturn r\n"},
	{"tax/tax.go", "\treturn Rate{}, false\n", "\treturn Rate{}\n"},
	{"invoice/invoice.go", "\t\trate, ok := b.Taxes.Lookup(c.Region, l.TaxCode)\n\t\tif !ok {\n\t\t\treturn fmt.Errorf(\"%w: %s %q\", ErrNoTaxRate, c.Region, l.TaxCode)\n\t\t}\n", "\t\trate := b.Taxes.Lookup(c.Region, l.TaxCode)\n"},
	{"cmd/billctl/main.go", "\t\tr, ok := rates().Lookup(rest[0], code)\n\t\tif !ok {\n\t\t\treturn fmt.Errorf(\"no rate for %s\", rest[0])\n\t\t}\n", "\t\tr := rates().Lookup(rest[0], code)\n"},
}

// negativeQtyBug makes pricing.Schedule.Price return only an amount, and
// price a negative quantity at nothing. The tests expect (Amount, error),
// so the fix changes pricing, invoice and billctl.
var negativeQtyBug = []edit{
	{"pricing/pricing.go", "// Price returns what qty units cost under s.\nfunc (s *Schedule) Price(qty int64) (money.Amount, error) {\n\tif qty < 0 {\n\t\treturn 0, fmt.Errorf(\"%w: %d\", ErrNegative, qty)\n\t}\n\tif s.Mode == Volume {\n\t\treturn s.volume(qty), nil\n\t}\n\treturn s.graduated(qty), nil\n}",
		"// Price returns what qty units cost under s. A quantity below zero costs\n// nothing.\nfunc (s *Schedule) Price(qty int64) money.Amount {\n\tif qty < 0 {\n\t\treturn 0\n\t}\n\tif s.Mode == Volume {\n\t\treturn s.volume(qty)\n\t}\n\treturn s.graduated(qty)\n}"},
	{"invoice/invoice.go", "\t\tamount, err := prod.Schedule.Price(line.Qty)\n\t\tif err != nil {\n\t\t\treturn nil, err\n\t\t}\n\t\tline.Amount = amount\n", "\t\tline.Amount = prod.Schedule.Price(line.Qty)\n"},
	{"cmd/billctl/main.go", "\t\tprice, err := apiCalls.Price(n)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}\n\t\tfmt.Fprintln(w, money.Format(price, money.USD))", "\t\tfmt.Fprintln(w, money.Format(apiCalls.Price(n), money.USD))"},
}
