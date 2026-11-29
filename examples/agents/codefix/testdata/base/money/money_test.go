package money

import "testing"

func TestSum(t *testing.T) {
	if got := Sum([]int{100, 250, 50}); got != 400 {
		t.Fatalf("Sum = %d, want 400", got)
	}
}

func TestSumWithAFreeItem(t *testing.T) {
	if got := Sum([]int{100, 0, 250}); got != 350 {
		t.Fatalf("Sum = %d, want 350", got)
	}
}

func TestMax(t *testing.T) {
	if got, ok := Max([]int{100, 250, 50}); got != 250 || !ok {
		t.Fatalf("Max = %d, %v, want 250, true", got, ok)
	}
}

func TestMaxOfNothing(t *testing.T) {
	if got, ok := Max(nil); got != 0 || ok {
		t.Fatalf("Max(nil) = %d, %v, want 0, false", got, ok)
	}
}
