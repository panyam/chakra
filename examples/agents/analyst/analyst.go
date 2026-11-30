// Package analyst is an agent that answers questions about a dataset by
// writing and running SQL, then writes a short report (#356). The dataset
// is Spoke, a year of a small city's bike share, in a SQLite fixture. The
// eval asks twenty questions in the style of BIRD's mini-dev. A case
// passes when the answer's final query returns the same rows as the gold
// query, and its report states the answer.
package analyst

import (
	"context"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/panyam/chakra"
	"github.com/panyam/chakra/eval"
)

// Instructions is the agent's system prompt on every step.
const Instructions = "You answer questions about Spoke, a city bike share, from its SQLite database. Use the run_sql tool to explore the data and to run your queries. Don't answer from memory.\n" +
	"End your answer with the final query in a ```sql block, then a report of one to three sentences that states the answer.\n" +
	"The final query returns only the answer: one row with one value when the question asks for one thing, not a table to read it from."

// Ladder returns analyst's steps over its questions about Spoke.
func Ladder(ctx context.Context) (eval.Ladder, func(), error) {
	return ladder(ctx, dataset{name: "analyst", questions: questions, open: openDB})
}

// dataset is a database and the questions a ladder asks about it.
type dataset struct {
	// name is the ladder's.
	name string
	// instructions replaces the agent's prompt, for a database other than
	// Spoke. Empty keeps it.
	instructions string
	questions    []question
	open         func() (*database, error)
}

// ladder returns analyst's steps over ds. A question with no says gets the
// gold query's value when it returns one, and no report scorer when it
// returns more.
func ladder(ctx context.Context, ds dataset) (eval.Ladder, func(), error) {
	d, err := ds.open()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	var cs []eval.SuiteCase
	for _, q := range ds.questions {
		want, err := d.query(context.Background(), q.gold)
		if err != nil {
			d.close()
			return eval.Ladder{}, nil, fmt.Errorf("analyst: gold query for %q: %w", q.text, err)
		}
		if len(q.says) == 0 && len(want.vals) == 1 && len(want.cols) == 1 {
			q.says = []string{cell(want.vals[0][0])}
		}
		cs = append(cs, eval.SuiteCase{
			Scenario: eval.Scenario{Name: q.text, Turns: []string{q.text}},
			Scorers: func(agent.Provider) []eval.Scorer {
				ss := []eval.Scorer{rowsScorer(d, q, want)}
				if len(q.says) > 0 {
					ss = append(ss, reportScorer(q))
				}
				return append(ss, eval.NoError())
			},
		})
	}
	tools, err := d.tools()
	if err != nil {
		d.close()
		return eval.Ladder{}, nil, err
	}
	schema, err := d.schema()
	if err != nil {
		d.close()
		return eval.Ladder{}, nil, err
	}
	samples, err := d.samples(context.Background())
	if err != nil {
		d.close()
		return eval.Ladder{}, nil, err
	}
	up, upErr := frontierOf(ctx)
	return eval.Ladder{
		Name: ds.name,
		Steps: []eval.Step{
			{Name: "run_sql", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.Tools = tools
				if ds.instructions != "" {
					cfg.Instructions = ds.instructions
				}
				return cfg, nil
			}},
			{Name: "+ schema", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.Instructions += "\n\nThe database's tables:\n\n" + schema
				return cfg, nil
			}},
			{Name: "+ sample rows", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.Instructions += "\n\n" + samples
				return cfg, nil
			}},
			{Name: "+ run check", Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				cfg.TurnEnd = append(slices.Clip(cfg.TurnEnd), runCheck(d))
				return cfg, nil
			}},
			{Name: "+ vote", Driver: vote(d, nil)},
			{Name: "+ frontier on split", Driver: vote(d, up), Configure: func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
				return cfg, upErr
			}},
		},
		Cases: cs,
	}, d.close, nil
}

// schema is the CREATE statement of every table.
func (d *database) schema() (string, error) {
	rs, err := d.db.Query(`SELECT sql FROM sqlite_master WHERE type = 'table' ORDER BY rowid`)
	if err != nil {
		return "", err
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			return "", err
		}
		out = append(out, s+";")
	}
	return strings.Join(out, "\n\n"), rs.Err()
}

// samples is three rows of every table, then a profile of each text
// column. A column with up to 20 values lists them, quoted, so a stray
// case or a trailing space shows. A column with more lists the shapes its
// values take, when there are at most four, such as a date written two
// ways.
func (d *database) samples(ctx context.Context) (string, error) {
	tables, err := d.query(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY rowid`)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Three rows of each table:\n")
	var profile []string
	for _, t := range tables.vals {
		name := cell(t[0])
		r, err := d.query(ctx, "SELECT * FROM "+ident(name)+" LIMIT 3")
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n%s:\n%s", name, r.text(3))
		for _, c := range r.cols {
			p, err := d.profile(ctx, name, c)
			if err != nil {
				return "", err
			}
			if p != "" {
				profile = append(profile, fmt.Sprintf("%s.%s: %s", name, c, p))
			}
		}
	}
	if len(profile) > 0 {
		b.WriteString("\nThe text columns' values, or the shapes they take (9 is a digit, a is a letter):\n")
		for _, p := range profile {
			b.WriteString(p + "\n")
		}
	}
	return b.String(), nil
}

// profile describes a text column's values, or "" when it has none worth
// listing.
func (d *database) profile(ctx context.Context, table, col string) (string, error) {
	v, err := d.query(ctx, fmt.Sprintf("SELECT %s, COUNT(*) FROM %s WHERE typeof(%s) = 'text' GROUP BY 1 ORDER BY 1", ident(col), ident(table), ident(col)))
	if err != nil {
		return "", err
	}
	if len(v.vals) == 0 {
		return "", nil
	}
	if len(v.vals) <= 20 {
		var vs []string
		for _, row := range v.vals {
			vs = append(vs, fmt.Sprintf("'%s' (%v)", cell(row[0]), row[1]))
		}
		return strings.Join(vs, ", "), nil
	}
	shapes := map[string]int64{}
	for _, row := range v.vals {
		n, _ := row[1].(int64)
		shapes[shape(cell(row[0]))] += n
	}
	if len(shapes) > 4 {
		return "", nil
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(shapes)) {
		out = append(out, fmt.Sprintf("'%s' (%d rows)", k, shapes[k]))
	}
	return strings.Join(out, ", "), nil
}

// ident quotes a table or column name for SQL, since BIRD's have spaces,
// such as "Academic Year".
func ident(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// shape is s with each digit as 9 and each letter as a.
func shape(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsDigit(r):
			return '9'
		case unicode.IsLetter(r):
			return 'a'
		}
		return r
	}, s)
}

// runCheck runs the answer's final query and refuses an answer with no
// query, a query that fails, or one that returns nothing. On the last
// step it accepts what it gets.
func runCheck(d *database) agent.TurnEndHook {
	return func(ctx context.Context, info agent.TurnEndInfo) (agent.TurnEndVerdict, error) {
		if info.StepsLeft <= 1 {
			return agent.TurnEndVerdict{}, nil
		}
		q, ok := finalSQL(info.Text)
		if !ok {
			return agent.TurnEndVerdict{Continue: "Your answer has no ```sql block. End with the final query in one, then the report."}, nil
		}
		r, err := d.query(ctx, q)
		if err != nil {
			return agent.TurnEndVerdict{Continue: "Your final query fails: " + err.Error() + ". Fix it with run_sql, then answer again."}, nil
		}
		if r.empty() {
			return agent.TurnEndVerdict{Continue: "Your final query returns no rows. Check with run_sql the values your WHERE compares against, then answer again."}, nil
		}
		return agent.TurnEndVerdict{}, nil
	}
}

// rowsScorer passes when the answer's final query returns want's rows.
func rowsScorer(d *database, q question, want *rows) eval.Scorer {
	return scorer(func(r eval.Result) eval.Score {
		s := eval.Score{Name: "Rows", Want: clipRows(want)}
		if r.Turn == nil {
			s.Detail = "no answer"
			return s
		}
		sql, ok := finalSQL(r.Turn.Text)
		if !ok {
			s.Detail = "no sql block"
			return s
		}
		got, err := d.query(context.Background(), sql)
		if err != nil {
			s.Detail = "the final query fails: " + err.Error()
			return s
		}
		if !matches(got, want) {
			s.Detail = "the final query returns " + clipRows(got)
			return s
		}
		s.Pass, s.Value = true, 1
		return s
	})
}

// clipRows is r's first rows on one line.
func clipRows(r *rows) string {
	var parts []string
	for i, row := range r.vals {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("... %d rows", len(r.vals)))
			break
		}
		cells := make([]string, len(row))
		for j, v := range row {
			cells[j] = cell(v)
		}
		parts = append(parts, strings.Join(cells, ", "))
	}
	if len(parts) == 0 {
		return "no rows"
	}
	return strings.Join(parts, "; ")
}

var numRE = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)

var normRE = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func norm(s string) string {
	return " " + strings.TrimSpace(normRE.ReplaceAllString(strings.ToLower(s), " ")) + " "
}

// numberWords are the numbers a report may spell out.
var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten",
	"eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen", "twenty"}

// states reports whether text states want: a number to within 0.01, or
// spelled out when it is a whole number up to twenty, or words as whole
// words, ignoring case.
func states(text, want string) bool {
	if w, err := strconv.ParseFloat(want, 64); err == nil {
		if i := int(w); float64(i) == w && i >= 0 && i < len(numberWords) && strings.Contains(norm(text), norm(numberWords[i])) {
			return true
		}
		for _, n := range numRE.FindAllString(text, -1) {
			if f, err := strconv.ParseFloat(strings.ReplaceAll(n, ",", ""), 64); err == nil && math.Abs(f-w) <= 0.0101 {
				return true
			}
		}
		return false
	}
	return strings.Contains(norm(text), norm(want))
}

// reportScorer passes when the report, outside its SQL, states one of the
// case's answers.
func reportScorer(q question) eval.Scorer {
	return scorer(func(r eval.Result) eval.Score {
		s := eval.Score{Name: "Report", Want: q.says[0]}
		if r.Turn == nil {
			s.Detail = "no answer"
			return s
		}
		text := report(r.Turn.Text)
		for _, w := range q.says {
			if states(text, w) {
				s.Pass, s.Value = true, 1
				return s
			}
		}
		s.Detail = "the report doesn't say " + q.says[0]
		return s
	})
}

type scorer func(eval.Result) eval.Score

func (f scorer) Score(r eval.Result) eval.Score { return f(r) }
