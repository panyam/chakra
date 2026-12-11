package analyst

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/panyam/chakra"
)

//go:embed testdata/spoke.sql
var fixture string

// maxRows is the most rows run_sql shows the model.
const maxRows = 50

// queryTimeout ends a query that runs too long, such as a join with no ON.
var queryTimeout = 5 * time.Second

// database is the fixture, loaded into a file in a temporary directory and
// opened read-only.
type database struct {
	db  *sql.DB
	dir string
}

// openDB writes the fixture to a new SQLite file and opens it read-only.
// close removes the file.
func openDB() (*database, error) {
	dir, err := os.MkdirTemp("", "analyst-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "spoke.db")
	w, err := sql.Open("sqlite3", path)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	_, err = w.Exec(fixture)
	w.Close()
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("analyst: loading the fixture: %w", err)
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_query_only=1")
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &database{db: db, dir: dir}, nil
}

// openFile opens the SQLite file at path read-only. close leaves the file.
func openFile(path string) (*database, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("analyst: %w. Run make fetch-bird in examples/agents/analyst", err)
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_query_only=1")
	if err != nil {
		return nil, err
	}
	return &database{db: db}, nil
}

func (d *database) close() {
	d.db.Close()
	if d.dir != "" {
		os.RemoveAll(d.dir)
	}
}

// refusal says why a statement can't run, naming its first word, so the
// case line shows what the model tried. A PRAGMA learns the SELECT form
// that reads the same thing.
func refusal(body string) error {
	word := strings.ToUpper(strings.SplitN(strings.TrimSpace(body)+" ", " ", 2)[0])
	if word == "" {
		return fmt.Errorf("the query is empty: run one SELECT or WITH statement")
	}
	if word == "PRAGMA" || strings.HasPrefix(word, "PRAGMA(") {
		return fmt.Errorf("only SELECT and WITH queries can run, and this one is a PRAGMA. To list a table's columns, run SELECT name, type FROM pragma_table_info('table')")
	}
	return fmt.Errorf("only SELECT and WITH queries can run, and this one starts with %s", word)
}

// rows is a query's result: its column names and its values, each a
// string, an int64, a float64 or nil.
type rows struct {
	cols []string
	vals [][]any
}

var readRE = regexp.MustCompile(`(?is)^\s*(select|with)\b`)

// leadingComments matches the comments before a statement's first word, so
// a query that opens with "-- count them" still reads as a SELECT (#428).
var leadingComments = regexp.MustCompile(`(?s)^(\s*(--[^\n]*(\n|$)|/\*.*?\*/))*`)

// query runs one read-only statement the model wrote, and ends it after
// queryTimeout. It refuses anything but a SELECT or a WITH, and more than
// one statement.
func (d *database) query(ctx context.Context, q string) (*rows, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return d.run(ctx, q)
}

// fixed runs a query the ladder itself wrote, such as a gold answer or a
// column profile, with no timeout: queryTimeout guards against the model's
// queries, and a busy machine can push a fixed one past it (chakra#518).
// Its error names the query.
func (d *database) fixed(ctx context.Context, q string) (*rows, error) {
	r, err := d.run(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("analyst: %s: %w", q, err)
	}
	return r, nil
}

// run runs one read-only statement with ctx's deadline.
func (d *database) run(ctx context.Context, q string) (*rows, error) {
	q = strings.TrimSpace(q)
	q = strings.TrimSuffix(q, ";")
	if body := leadingComments.ReplaceAllString(q, ""); !readRE.MatchString(body) {
		return nil, refusal(body)
	}
	if strings.Contains(q, ";") && strings.TrimSpace(q[strings.Index(q, ";")+1:]) != "" {
		return nil, fmt.Errorf("run one statement at a time")
	}
	rs, err := d.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return nil, err
	}
	out := &rows{cols: cols}
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		out.vals = append(out.vals, vals)
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// text is r as the model reads it: a header, then up to limit rows, with
// columns split by " | ".
func (r *rows) text(limit int) string {
	var b strings.Builder
	b.WriteString(strings.Join(r.cols, " | "))
	b.WriteByte('\n')
	for i, row := range r.vals {
		if i == limit {
			fmt.Fprintf(&b, "[%d of %d rows shown]\n", limit, len(r.vals))
			break
		}
		cells := make([]string, len(row))
		for j, v := range row {
			cells[j] = cell(v)
		}
		b.WriteString(strings.Join(cells, " | "))
		b.WriteByte('\n')
	}
	if len(r.vals) == 0 {
		b.WriteString("(no rows)\n")
	}
	return b.String()
}

func cell(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// empty reports whether r has no rows, or only one row of NULLs, as an
// aggregate over nothing returns.
func (r *rows) empty() bool {
	if len(r.vals) == 0 {
		return true
	}
	if len(r.vals) > 1 {
		return false
	}
	for _, v := range r.vals[0] {
		if v != nil {
			return false
		}
	}
	return true
}

// tools is run_sql over d.
func (d *database) tools() (*agent.FuncSource, error) {
	s := agent.NewFuncSource()
	err := agent.AddFunc(s, "run_sql", fmt.Sprintf("Run one read-only SQLite query (SELECT or WITH) on the database and return up to %d rows.", maxRows), func(ctx context.Context, in struct {
		Query string `json:"query" jsonschema_description:"the SQLite query"`
	}) (string, error) {
		r, err := d.query(ctx, in.Query)
		if err != nil {
			return "", err
		}
		return r.text(maxRows), nil
	}, agent.ReadOnly())
	if err != nil {
		return nil, err
	}
	return s, nil
}

// number reads v as a number.
func number(v any) (float64, bool) {
	switch v := v.(type) {
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}
	return 0, false
}

// same reports whether two cells hold the same value. Numbers match to
// within 0.01, so 29.4 matches 29.39, and 528 matches 528.0. Text matches
// exactly.
func same(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	x, xok := number(a)
	y, yok := number(b)
	if xok && yok {
		return math.Abs(x-y) <= 0.0101
	}
	return cell(a) == cell(b)
}

// matches reports whether got answers the same as want, in the style of
// BIRD's execution accuracy: the same rows in any order. got may have
// columns want lacks, such as a count beside the name a question asks
// for. Each of want's columns must match a different column of got.
func matches(got, want *rows) bool {
	if len(got.vals) != len(want.vals) || len(got.cols) < len(want.cols) {
		return false
	}
	n := len(want.cols)
	pick := make([]int, n)
	used := make([]bool, len(got.cols))
	var try func(i int) bool
	try = func(i int) bool {
		if i == n {
			return sameRows(got, want, pick)
		}
		for c := range got.cols {
			if used[c] {
				continue
			}
			used[c], pick[i] = true, c
			if try(i + 1) {
				return true
			}
			used[c] = false
		}
		return false
	}
	return try(0)
}

// sameRows reports whether got, cut to the columns pick names, holds
// want's rows, each matched once.
func sameRows(got, want *rows, pick []int) bool {
	taken := make([]bool, len(got.vals))
	for _, w := range want.vals {
		found := false
		for i, g := range got.vals {
			if taken[i] {
				continue
			}
			ok := true
			for j, c := range pick {
				if !same(g[c], w[j]) {
					ok = false
					break
				}
			}
			if ok {
				taken[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// key is r's rows as one string, in a fixed order, with numbers rounded to
// one decimal place. Two drafts whose results agree get the same key.
func (r *rows) key() string {
	lines := make([]string, len(r.vals))
	for i, row := range r.vals {
		cells := make([]string, len(row))
		for j, v := range row {
			if f, ok := number(v); ok {
				cells[j] = strconv.FormatFloat(math.Round(f*10)/10, 'f', 1, 64)
			} else {
				cells[j] = cell(v)
			}
		}
		slices.Sort(cells)
		lines[i] = strings.Join(cells, "\x1f")
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

var sqlBlockRE = regexp.MustCompile("(?s)```(?:sql|sqlite)?\\s*\n(.*?)```")

// finalSQL is the last fenced SQL block in an answer.
func finalSQL(text string) (string, bool) {
	m := sqlBlockRE.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return "", false
	}
	return strings.TrimSpace(m[len(m)-1][1]), true
}

// report is the answer with its SQL blocks taken out.
func report(text string) string {
	return strings.TrimSpace(sqlBlockRE.ReplaceAllString(text, " "))
}
