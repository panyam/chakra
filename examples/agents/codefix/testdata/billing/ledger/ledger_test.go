package ledger

import (
	"errors"
	"slices"
	"testing"
	"time"

	"example.com/billing/money"
)

func day(m time.Month, d int) time.Time { return time.Date(2026, m, d, 12, 0, 0, 0, time.UTC) }

func TestPost(t *testing.T) {
	l := New(money.USD)
	if err := l.Post("INV-1", 5000, day(3, 1), day(3, 31)); err != nil {
		t.Fatal(err)
	}
	if err := l.Post("INV-1", 5000, day(3, 1), day(3, 31)); !errors.Is(err, ErrDuplicate) {
		t.Errorf("second post: %v, want ErrDuplicate", err)
	}
	if l.Balance() != 5000 {
		t.Errorf("Balance = %d", l.Balance())
	}
}

func TestPayEarliestDueFirst(t *testing.T) {
	l := New(money.USD)
	l.Post("INV-2", 3000, day(3, 1), day(4, 15))
	l.Post("INV-1", 2000, day(2, 1), day(3, 15))
	got, err := l.Pay(2500, day(3, 20))
	if err != nil {
		t.Fatal(err)
	}
	want := []Allocation{{"INV-1", 2000}, {"INV-2", 500}}
	if !slices.Equal(got, want) {
		t.Errorf("Pay = %v, want %v", got, want)
	}
	if l.Balance() != 2500 {
		t.Errorf("Balance = %d, want 2500", l.Balance())
	}
}

// Invoices due on the same day are paid in the order they were posted.
func TestPaySameDueDateInPostingOrder(t *testing.T) {
	l := New(money.USD)
	due := day(4, 1)
	for _, n := range []string{"INV-7", "INV-3", "INV-5", "INV-4"} {
		l.Post(n, 1000, day(3, 1), due)
	}
	got, _ := l.Pay(1500, day(3, 20))
	want := []Allocation{{"INV-7", 1000}, {"INV-3", 500}}
	if !slices.Equal(got, want) {
		t.Errorf("Pay = %v, want %v", got, want)
	}
}

func TestOverpaymentIsCredit(t *testing.T) {
	l := New(money.USD)
	l.Post("INV-1", 1000, day(3, 1), day(3, 31))
	l.Pay(1500, day(3, 2))
	if l.Credit() != 500 || l.Balance() != -500 {
		t.Errorf("Credit = %d, Balance = %d", l.Credit(), l.Balance())
	}
	if len(l.Open()) != 0 {
		t.Errorf("Open = %v, want none", l.Open())
	}
	if _, err := l.Pay(0, day(3, 3)); !errors.Is(err, ErrNotPositive) {
		t.Errorf("Pay(0): %v", err)
	}
}

func TestRefund(t *testing.T) {
	l := New(money.USD)
	l.Post("INV-1", 1000, day(3, 1), day(3, 31))
	l.Pay(600, day(3, 2))
	if err := l.Refund("INV-1", 700, day(3, 3)); !errors.Is(err, ErrOverRefund) {
		t.Errorf("refund over what was paid: %v", err)
	}
	if err := l.Refund("INV-9", 100, day(3, 3)); !errors.Is(err, ErrUnknownInvoice) {
		t.Errorf("refund of an unknown invoice: %v", err)
	}
	if err := l.Refund("INV-1", 200, day(3, 3)); err != nil {
		t.Fatal(err)
	}
	open := l.Open()
	if len(open) != 1 || open[0].Open != 600 {
		t.Errorf("Open after refund = %v", open)
	}
}

func TestLastPayment(t *testing.T) {
	l := New(money.USD)
	if _, ok := l.LastPayment(); ok {
		t.Error("an empty ledger has a last payment")
	}
	l.Post("INV-1", 1000, day(3, 1), day(3, 31))
	l.Pay(300, day(3, 5))
	l.Pay(200, day(3, 9))
	if e, ok := l.LastPayment(); !ok || e.Amount != -200 {
		t.Errorf("LastPayment = %v, %v", e, ok)
	}
	if es := l.Entries(); len(es) != 3 || es[0].Kind != Charge {
		t.Errorf("Entries = %v", es)
	}
}

func TestAging(t *testing.T) {
	l := New(money.USD)
	l.Post("A", 100, day(1, 1), day(1, 10))
	l.Post("B", 200, day(2, 1), day(2, 20))
	l.Post("C", 400, day(3, 1), day(3, 25))
	l.Post("D", 800, day(4, 1), day(5, 1))
	got := l.Aging(day(4, 15))
	want := [4]money.Amount{400, 200, 0, 100}
	if got != want {
		t.Errorf("Aging = %v, want %v", got, want)
	}
}
