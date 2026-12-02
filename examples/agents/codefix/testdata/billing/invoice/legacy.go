package invoice

import (
	"time"

	"example.com/billing/calendar"
)

// DueDate is when an invoice for p falls due: termsDays after the period
// ends, moved off a weekend to the Monday after.
//
// Deprecated: billctl uses it to date invoices imported from v1, which
// counted terms from the end of the period and never moved a due date.
// Build sets Due itself, from the issue date.
func DueDate(p calendar.Period, termsDays int) time.Time {
	return p.End.AddDate(0, 0, termsDays)
}
