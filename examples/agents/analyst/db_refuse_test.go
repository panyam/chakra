package analyst

import (
	"context"
	"strings"
	"testing"
)

// A query that opens with a comment is still a SELECT, and runs (#428).
func TestRunSQLAllowsALeadingComment(t *testing.T) {
	d, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	for _, q := range []string{
		"-- count the stations\nSELECT COUNT(*) FROM stations",
		"/* stations */ SELECT COUNT(*) FROM stations",
		"-- one\n-- two\n  WITH s AS (SELECT * FROM stations) SELECT COUNT(*) FROM s",
	} {
		if _, err := d.query(context.Background(), q); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
}

// A refused statement says what it was, and a PRAGMA learns the SELECT form
// that reads a table's columns (#428).
func TestRunSQLRefusalNamesTheStatement(t *testing.T) {
	d, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	_, err = d.query(context.Background(), "PRAGMA table_info(stations)")
	if err == nil || !strings.Contains(err.Error(), "PRAGMA") || !strings.Contains(err.Error(), "pragma_table_info") {
		t.Errorf("err = %v, want one naming PRAGMA and pragma_table_info", err)
	}
	if _, err := d.query(context.Background(), "SELECT name FROM pragma_table_info('stations')"); err != nil {
		t.Errorf("the SELECT form the refusal suggests fails: %v", err)
	}
	if _, err := d.query(context.Background(), "DELETE FROM stations"); err == nil || !strings.Contains(err.Error(), "DELETE") {
		t.Errorf("err = %v, want one naming DELETE", err)
	}
}
