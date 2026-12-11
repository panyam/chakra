package analyst

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The 5s guard is for the model's queries. The ladder's own queries run
// without it, so a busy machine can't fail the ladder before it starts
// (chakra#518).
func TestOnlyTheModelsQueriesTimeOut(t *testing.T) {
	d, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	defer func(was time.Duration) { queryTimeout = was }(queryTimeout)
	queryTimeout = time.Nanosecond
	const q = "SELECT COUNT(*) FROM stations"
	if _, err := d.query(context.Background(), q); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("query: err = %v, want context.DeadlineExceeded", err)
	}
	if _, err := d.fixed(context.Background(), q); err != nil {
		t.Errorf("fixed: %v", err)
	}
	if _, err := d.samples(context.Background()); err != nil {
		t.Errorf("samples: %v", err)
	}
}
