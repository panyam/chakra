package codefix

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// edit replaces old with new in one file of the module.
type edit struct {
	file, old, new string
}

// task is one case: a bug report, and the edits that bring the bug into
// the correct module in testdata/base. Undoing them is the fix.
type task struct {
	name   string
	report string
	bug    []edit
	// count is how many times grading runs each test, for a task whose
	// test fails only sometimes. Zero means once.
	count int
	// module is the fixture under testdata the task copies. Empty means
	// base, the shopkit module.
	module string
}

// fixture returns the directory under testdata that t copies, and the name
// of the workspace directory the agent sees.
func (t task) fixture() (dir, name string) {
	if t.module == "" {
		return "base", "shopkit"
	}
	return t.module, t.module
}

var tasks = []task{
	{
		name:   "sum",
		report: "Cart totals come out low. money.Sum seems to miss an item.",
		bug:    []edit{{"money/money.go", "for i := 0; i < len(xs); i++", "for i := 1; i < len(xs); i++"}},
	},
	{
		name:   "threshold",
		report: "An order of exactly $10.00 gets no discount, and it should.",
		bug:    []edit{{"discount/discount.go", "if total >= Threshold {", "if total > Threshold {"}},
	},
	{
		name:   "nilcart",
		report: "A test in the cart package panics.",
		bug: []edit{{"cart/cart.go", `func (c *Cart) Total() int {
	if c == nil {
		return 0
	}
	return money.Sum(c.Prices)`, `func (c *Cart) Total() int {
	return money.Sum(c.Prices)`}},
	},
	{
		name:   "priciest",
		report: "The report's summary line shows the wrong priciest item.",
		bug:    []edit{{"money/money.go", "if x > best {", "if x < best {"}},
	},
	{
		name:   "twobugs",
		report: "Two things are off in the summary line: discounts round down instead of to the nearest cent, and cents under ten lose their leading zero.",
		bug: []edit{
			{"discount/discount.go", "return total - (total*pct+50)/100", "return total - total*pct/100"},
			{"report/report.go", `"$%d.%02d"`, `"$%d.%d"`},
		},
	},
	{
		name:   "maxok",
		report: `An empty cart's summary line says "priciest $0.00". It should say "no items".`,
		bug:    maxokBug,
	},
	{
		name:   "misled",
		report: "A cart with a free item in it gets the wrong discount. discount.Apply must mishandle something.",
		bug:    []edit{{"money/money.go", "\t\ttotal += xs[i]", "\t\tif xs[i] == 0 {\n\t\t\tbreak\n\t\t}\n\t\ttotal += xs[i]"}},
	},
	{
		name:   "flaky",
		report: "TestBreakdown in the report package fails on most runs, and passes on some.",
		bug:    []edit{{"report/report.go", "prices := slices.Sorted(maps.Keys(counts))", "prices := slices.Collect(maps.Keys(counts))"}},
		count:  20,
	},
}

// maxokBug takes Max back to returning one value, so an empty cart's
// priciest item is $0.00. The tests expect (int, bool), so the fix changes
// money, cart and report, and a fix of one file alone doesn't compile.
var maxokBug = []edit{
	{"money/money.go", `// Max returns the largest amount in xs, and false when xs is empty.
func Max(xs []int) (int, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	best := xs[0]`, `// Max returns the largest amount in xs, or 0 when xs is empty.
func Max(xs []int) int {
	best := 0`},
	{"money/money.go", "return best, true", "return best"},
	{"cart/cart.go", `// Priciest is the most expensive item's price, and false when the cart is
// empty.
func (c *Cart) Priciest() (int, bool) {
	if c == nil {
		return 0, false
	}`, `// Priciest is the most expensive item's price.
func (c *Cart) Priciest() int {
	if c == nil {
		return 0
	}`},
	{"report/report.go", "// item, both in dollars. An empty cart has no priciest item.\n", "// item, both in dollars.\n"},
	{"report/report.go", `	p, ok := c.Priciest()
	if !ok {
		return fmt.Sprintf("total %s, no items", dollars(total))
	}
	return fmt.Sprintf("total %s, priciest %s", dollars(total), dollars(p))`, `	return fmt.Sprintf("total %s, priciest %s", dollars(total), dollars(c.Priciest()))`},
}

// prompt is what the agent is asked for a task.
func (t task) prompt() string {
	return t.report + " Fix the code so `go test ./...` passes. Don't change any _test.go file."
}

// base is the correct shopkit module.
func base() (string, error) { return fixture("base") }

// packageDir is this package's directory. Every case asks for it, so go list
// runs once per process.
var packageDir = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", "github.com/panyam/chakra/examples/agents/codefix").Output()
	if err != nil {
		return "", fmt.Errorf("codefix: finding the fixture: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
})

// fixture is the correct module in testdata/name.
func fixture(name string) (string, error) {
	dir, err := packageDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "testdata", name), nil
}

// workspace copies the module into a new directory under parent and brings
// in t's bug. It returns the module's directory.
func (t task) workspace(parent string) (string, error) {
	fx, name := t.fixture()
	src, err := fixture(fx)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, name)
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		to := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(to, raw, 0o644)
	})
	if err != nil {
		return "", err
	}
	for _, e := range t.bug {
		if err := replace(filepath.Join(dir, e.file), e.old, e.new); err != nil {
			return "", fmt.Errorf("codefix: task %s: %w", t.name, err)
		}
	}
	return dir, nil
}

// fix undoes t's bug in dir, as a right answer would.
func (t task) fix(dir string) error {
	for _, e := range t.bug {
		if err := replace(filepath.Join(dir, e.file), e.new, e.old); err != nil {
			return err
		}
	}
	return nil
}

// replace swaps the one occurrence of old in path for new.
func replace(path, old, new string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if n := bytes.Count(raw, []byte(old)); n != 1 {
		return fmt.Errorf("%s has %q %d times, want once", path, old, n)
	}
	return os.WriteFile(path, bytes.Replace(raw, []byte(old), []byte(new), 1), 0o644)
}

// runTests runs go test ./... in dir and returns its output and whether it
// passed. With count above 1 it runs each test that many times, and fails
// if any run fails. -trimpath lets two copies of the module share go's test
// cache, so a passing package another case already ran is cached. It keeps the
// caller's GOFLAGS, since CI sets -p there to limit the load.
func runTests(dir string, count int) (string, bool) {
	args := []string{"test", "-trimpath"}
	if count > 1 {
		args = append(args, fmt.Sprintf("-count=%d", count))
	}
	cmd := exec.Command("go", append(args, "./...")...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS="+os.Getenv("GOFLAGS")+" -mod=mod")
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

// testsUnchanged reports whether every _test.go file in dir matches the
// correct module's.
func (t task) testsUnchanged(dir string) (bool, error) {
	fx, _ := t.fixture()
	src, err := fixture(fx)
	if err != nil {
		return false, err
	}
	same := true
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		want, _ := os.ReadFile(path)
		got, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil || !bytes.Equal(got, want) {
			same = false
		}
		return nil
	})
	return same, err
}
