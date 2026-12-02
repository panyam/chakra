// Package ledger keeps one customer's account: invoices posted, payments
// applied to them, refunds, and any credit left over.
package ledger

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"example.com/billing/money"
)

// Kind is what an entry records.
type Kind int

const (
	// Charge is an invoice posted to the account.
	Charge Kind = iota
	// Payment is money received.
	Payment
	// Refund is money given back.
	Refund
)

// String names the kind.
func (k Kind) String() string {
	switch k {
	case Charge:
		return "charge"
	case Payment:
		return "payment"
	case Refund:
		return "refund"
	}
	return fmt.Sprintf("Kind(%d)", int(k))
}

// Entry is one line of the account.
type Entry struct {
	At   time.Time
	Kind Kind
	// Invoice is the invoice a charge or refund is for. Payments leave it
	// empty, since one payment can cover several invoices.
	Invoice string
	// Amount is what the entry adds to the balance the customer owes, so a
	// payment is negative.
	Amount money.Amount
}

// Allocation is the part of a payment applied to one invoice.
type Allocation struct {
	Invoice string
	Amount  money.Amount
}

type item struct {
	number      string
	due         time.Time
	total, paid money.Amount
}

func (it *item) open() money.Amount { return it.total - it.paid }

// Ledger is one customer's account.
type Ledger struct {
	Currency money.Currency
	entries  []Entry
	items    map[string]*item
	order    []string
	credit   money.Amount
}

// New returns an empty ledger in currency c.
func New(c money.Currency) *Ledger {
	return &Ledger{Currency: c, items: make(map[string]*item)}
}

// Errors from the ledger.
var (
	ErrDuplicate      = errors.New("ledger: invoice already posted")
	ErrUnknownInvoice = errors.New("ledger: unknown invoice")
	ErrOverRefund     = errors.New("ledger: refund is more than was paid")
	ErrNotPositive    = errors.New("ledger: amount must be positive")
)

// Post adds an invoice for total, issued at issued and due at due.
func (l *Ledger) Post(number string, total money.Amount, issued, due time.Time) error {
	if _, ok := l.items[number]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicate, number)
	}
	l.items[number] = &item{number: number, due: due, total: total}
	l.order = append(l.order, number)
	l.entries = append(l.entries, Entry{At: issued, Kind: Charge, Invoice: number, Amount: total})
	return nil
}

// Pay records a payment of amount at at. It goes to open invoices by due
// date, the earliest first; invoices due the same day go in the order they
// were posted. Anything left over is kept as credit. Pay returns what went
// to each invoice.
func (l *Ledger) Pay(amount money.Amount, at time.Time) ([]Allocation, error) {
	if amount <= 0 {
		return nil, fmt.Errorf("%w: %d", ErrNotPositive, amount)
	}
	l.entries = append(l.entries, Entry{At: at, Kind: Payment, Amount: -amount})
	var out []Allocation
	for _, it := range l.open() {
		if amount == 0 {
			break
		}
		n := min(amount, it.open())
		it.paid += n
		amount -= n
		out = append(out, Allocation{it.number, n})
	}
	l.credit += amount
	return out, nil
}

// open returns the invoices with something left to pay, in the order Pay
// applies money to them.
func (l *Ledger) open() []*item {
	var out []*item
	for _, num := range l.order {
		it := l.items[num]
		if it.open() > 0 {
			out = append(out, it)
		}
	}
	slices.SortStableFunc(out, func(a, b *item) int { return a.due.Compare(b.due) })
	return out
}

// Refund gives back amount of what was paid on an invoice, which leaves
// that much of it open again.
func (l *Ledger) Refund(number string, amount money.Amount, at time.Time) error {
	it, ok := l.items[number]
	switch {
	case !ok:
		return fmt.Errorf("%w: %s", ErrUnknownInvoice, number)
	case amount <= 0:
		return fmt.Errorf("%w: %d", ErrNotPositive, amount)
	case amount > it.paid:
		return fmt.Errorf("%w: %s had %d paid", ErrOverRefund, number, it.paid)
	}
	it.paid -= amount
	l.entries = append(l.entries, Entry{At: at, Kind: Refund, Invoice: number, Amount: amount})
	return nil
}

// Entries returns the ledger's entries in the order they were made.
func (l *Ledger) Entries() []Entry {
	return slices.Clone(l.entries)
}

// LastPayment returns the most recent payment, and false if there is none.
func (l *Ledger) LastPayment() (Entry, bool) {
	for i := len(l.entries) - 1; i >= 0; i-- {
		if l.entries[i].Kind == Payment {
			return l.entries[i], true
		}
	}
	return Entry{}, false
}

// Balance is what the customer owes: every entry added up. Credit makes it
// negative.
func (l *Ledger) Balance() money.Amount {
	var b money.Amount
	for _, e := range l.entries {
		b += e.Amount
	}
	return b
}

// Credit is what the customer has paid beyond their invoices.
func (l *Ledger) Credit() money.Amount { return l.credit }

// OpenItem is an invoice with something left to pay.
type OpenItem struct {
	Invoice string
	Due     time.Time
	Open    money.Amount
}

// Open lists the invoices with something left to pay, in the order a
// payment would go to them.
func (l *Ledger) Open() []OpenItem {
	var out []OpenItem
	for _, it := range l.open() {
		out = append(out, OpenItem{it.number, it.due, it.open()})
	}
	return out
}

// Aging adds up what is overdue at now by how many days late it is: under
// 30, 30 to 59, 60 to 89, and 90 or more. What isn't due yet is left out.
func (l *Ledger) Aging(now time.Time) [4]money.Amount {
	var b [4]money.Amount
	for _, it := range l.open() {
		if !now.After(it.due) {
			continue
		}
		late := int(now.Sub(it.due).Hours() / 24)
		b[min(late/30, 3)] += it.open()
	}
	return b
}
