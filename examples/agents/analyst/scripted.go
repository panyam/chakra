package analyst

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// Scripted is a stand-in model for CI. It knows each question's gold query
// and has one habit for each step to correct. The habits copy what Haiku
// 5.5 did in the calibration runs (#356), and what a smaller model does
// more often:
//
//   - With no schema, it guesses a repairs table called maintenance, and
//     answers with the query that fails. The schema step names the table.
//   - Until it sees the values, it filters on what the question says: plan
//     'S', issue 'brakes', district 'Old Town', April as 2025-04. The
//     sample rows show the lower-case codes, the trailing spaces, the
//     district codes and March and April's other date format.
//   - On a month question it writes EXTRACT(MONTH FROM ...), which SQLite
//     lacks. The run check refuses the failing query, and it rewrites it
//     with strftime.
//   - On two questions its first draft is wrong: it counts Kings Cross by
//     one id, as Haiku did, and divides integers for a percentage. Two
//     drafts out of three are right, so the vote fixes both.
//   - On one question every draft is wrong in its own way, so the vote
//     splits. The frontier model answers with the gold query.
//
// Each step passes more in CI, with no model. Only a live run says what a
// step does for a real one.
func Scripted() agent.Provider { return scripted{} }

// ScriptedFrontier is the stand-in for the frontier model: it answers
// every question with its gold query.
func ScriptedFrontier() agent.Provider { return scripted{frontier: true} }

type scripted struct{ frontier bool }

// ProviderCapabilities says the stand-in takes a seed, so the vote's
// drafts differ.
func (scripted) ProviderCapabilities() agent.Capabilities { return agent.Capabilities{Seed: true} }

func (s scripted) Stream(ctx context.Context, req agent.ProviderRequest) (agent.Stream, error) {
	return agent.NewStubProvider(s.reply(req)).Stream(ctx, req)
}

func (s scripted) Generate(ctx context.Context, req agent.ProviderRequest) (*agent.ProviderResponse, error) {
	return agent.NewStubProvider(s.reply(req)).Generate(ctx, req)
}

// habit is how the stand-in gets one question wrong.
type habit struct {
	// guess is its query with no schema, on a table that doesn't exist.
	guess string
	// naive is its query until it sees the values.
	naive string
	// dialect is its query until the run check refuses it.
	dialect string
	// drafts are its queries by seed, and drafts[0] with no seed. An empty
	// draft is the gold query.
	drafts []string
}

var habits = map[string]habit{
	"How many trips started at stations in the Old Town district?": {
		naive: `SELECT COUNT(*) FROM trips t JOIN stations s ON s.id = t.start_station WHERE s.district = 'Old Town'`},
	"How many trips were taken on electric bikes in July 2025?": {
		dialect: `SELECT COUNT(*) FROM trips t JOIN bikes b ON b.id = t.bike_id WHERE b.kind = 'E' AND EXTRACT(MONTH FROM t.started_at) = 7`},
	"What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.": {
		drafts: []string{`SELECT ROUND(100 * SUM(member_id IS NULL) / COUNT(*), 2) FROM trips`, "", ""}},
	"How many members on the student plan joined in 2024?": {
		naive: `SELECT COUNT(*) FROM members WHERE plan = 'S' AND substr(joined, 7, 4) = '2024'`},
	"What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.": {
		naive: `SELECT ROUND(AVG((julianday(ended_at) - julianday(started_at)) * 1440), 1) FROM trips t JOIN members m ON m.id = t.member_id WHERE m.plan = 'A' AND t.ended_at IS NOT NULL AND t.started_at LIKE '2025-06-%'`},
	"Which bike has had the most repairs? Give its id.": {
		guess: `SELECT bike_id FROM maintenance GROUP BY bike_id ORDER BY COUNT(*) DESC LIMIT 1`},
	"How many electric bikes have a repair that is still open?": {
		guess: `SELECT COUNT(DISTINCT m.bike_id) FROM maintenance m JOIN bikes b ON b.id = m.bike_id WHERE b.kind = 'E' AND m.fixed IS NULL`},
	"In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.": {
		dialect: `SELECT EXTRACT(MONTH FROM t.started_at) FROM trips t JOIN members m ON m.id = t.member_id WHERE UPPER(m.plan) = 'M' GROUP BY 1 ORDER BY SUM(t.fare_cents) DESC LIMIT 1`},
	"On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.": {
		guess: `SELECT ROUND(AVG(julianday(fixed) - julianday(reported)), 2) FROM maintenance WHERE issue = 'flat tyre'`,
		naive: `SELECT ROUND(AVG(julianday(fixed) - julianday(reported)), 2) FROM repairs WHERE issue = 'flat tyre' AND fixed IS NOT NULL`},
	"How many trips started in April 2025?": {
		naive: `SELECT COUNT(*) FROM trips WHERE started_at LIKE '2025-04-%'`},
	"How many trips started at Kings Cross station in 2025?": {
		drafts: []string{`SELECT COUNT(*) FROM trips WHERE start_station = 11`, "", ""}},
	"How many repairs were for brakes?": {
		guess: `SELECT COUNT(*) FROM maintenance WHERE issue = 'brakes'`,
		naive: `SELECT COUNT(*) FROM repairs WHERE issue = 'brakes'`},
	"How many trips did members on the student plan take from January to March 2025?": {
		drafts: []string{
			`SELECT COUNT(*) FROM trips t JOIN members m ON m.id = t.member_id WHERE m.plan = 'S' AND t.started_at BETWEEN '2025-01-01' AND '2025-03-31 23:59:59'`,
			`SELECT COUNT(*) FROM trips t JOIN members m ON m.id = t.member_id WHERE UPPER(m.plan) = 'S' AND t.started_at BETWEEN '2025-01-01' AND '2025-03-31 23:59:59'`,
			`SELECT COUNT(*) FROM trips t JOIN members m ON m.id = t.member_id WHERE m.plan = 'S' AND ` + ts("t.started_at") + ` BETWEEN '2025-01-01' AND '2025-03-31 23:59:59'`,
		}},
}

// seen is what a conversation has done so far.
type seen struct {
	question *question
	schema   bool
	profile  bool
	refused  bool
	ran      string
	result   string
}

func look(req agent.ProviderRequest) seen {
	s := seen{
		schema:  strings.Contains(req.Instructions, "The database's tables"),
		profile: strings.Contains(req.Instructions, "shapes they take"),
	}
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleUser:
			if s.question == nil {
				s.question = find(m.Text)
			}
			s.refused = s.refused || strings.Contains(m.Text, "Your final query fails")
		case agent.RoleSystem:
			s.refused = s.refused || strings.Contains(m.Text, "Your final query fails")
		case agent.RoleAssistant:
			for _, tc := range m.ToolCalls {
				var a struct{ Query string }
				_ = json.Unmarshal(tc.Args.Raw(), &a)
				s.ran = a.Query
			}
		case agent.RoleTool:
			s.result = m.Text
		}
	}
	return s
}

func find(text string) *question {
	for i := range questions {
		if strings.Contains(text, questions[i].text) {
			return &questions[i]
		}
	}
	bird, _ := birdQuestions()
	for i := range bird {
		if strings.Contains(text, bird[i].text) {
			return &bird[i]
		}
	}
	return nil
}

// pick is the query the stand-in writes next.
func (sc scripted) pick(s seen, seed *int) string {
	q := s.question
	if sc.frontier {
		return q.gold
	}
	h, ok := habits[q.text]
	if !ok && q.trap == "bird" {
		h = birdHabit(*q)
	}
	switch {
	case !s.schema && h.guess != "":
		return h.guess
	case !s.profile && h.naive != "":
		return h.naive
	case h.dialect != "" && !s.refused:
		return h.dialect
	case h.drafts != nil:
		i := 0
		if seed != nil {
			i = *seed % len(h.drafts)
		}
		if h.drafts[i] != "" {
			return h.drafts[i]
		}
	}
	return q.gold
}

// reply runs its query with run_sql, then answers with it and the first
// value the tool returned.
func (sc scripted) reply(req agent.ProviderRequest) agent.StubTurn {
	s := look(req)
	if s.question == nil {
		return agent.StubTurn{Text: "I don't know."}
	}
	q := sc.pick(s, req.Seed)
	if s.ran != q {
		b, _ := json.Marshal(map[string]string{"query": q})
		return agent.StubTurn{ToolCalls: []agent.ToolCall{{ID: "q", Name: "run_sql", Args: core.NewRawJSON(b)}}}
	}
	return agent.StubTurn{Text: "```sql\n" + q + "\n```\n" + reportOf(s.result)}
}

// reportOf states the first value of a run_sql result, or says the query
// failed or found nothing.
func reportOf(result string) string {
	lines := strings.Split(strings.TrimSpace(result), "\n")
	if len(lines) < 2 {
		return "The query failed, so I can't say."
	}
	if strings.HasPrefix(lines[1], "(no rows)") {
		return "The query returned nothing, so I can't say."
	}
	return "The answer is " + strings.Split(lines[1], " | ")[0] + "."
}

// birdTables are the stand-in's guesses at BIRD's table names before it
// sees the schema. It guesses schools right.
var birdTables = map[string]string{"frpm": "free_meals", "satscores": "sat_scores"}

var (
	birdTableRE = regexp.MustCompile(`\b(frpm|satscores)\b`)
	placeRE     = regexp.MustCompile(`'([A-Z][a-z]+(?: [A-Z][a-z]+)*)'`)
	yearRE      = regexp.MustCompile(`(?i)strftime\('%Y', ([^)]+)\)`)
)

// birdHabit is how the stand-in gets a BIRD question wrong, made from its
// gold query the way Spoke's habits are written by hand:
//
//   - With no schema, it names the meal and SAT tables free_meals and
//     sat_scores.
//   - Until it sees the values, it writes a capitalized name in the
//     question, such as a county, in upper case.
//   - It writes a year as EXTRACT(YEAR FROM ...), which SQLite lacks.
//   - On a question whose number is 5 or 7, its first draft counts the
//     answer's rows instead, and on number 12 every draft does, each a
//     different way, so the vote splits.
func birdHabit(q question) habit {
	var h habit
	if birdTableRE.MatchString(q.gold) {
		h.guess = birdTableRE.ReplaceAllStringFunc(q.gold, func(t string) string { return birdTables[t] })
	}
	if placeRE.MatchString(q.gold) {
		h.naive = placeRE.ReplaceAllStringFunc(q.gold, strings.ToUpper)
	}
	if yearRE.MatchString(q.gold) {
		h.dialect = yearRE.ReplaceAllString(q.gold, "EXTRACT(YEAR FROM $1)")
	}
	count := func(extra string) string { return "SELECT COUNT(*)" + extra + " FROM (" + q.gold + ")" }
	switch birdNumber(q) {
	case 5, 7:
		h.drafts = []string{count(""), "", ""}
	case 12:
		h.drafts = []string{count(""), count(" + 1"), count(" + 2")}
	}
	return h
}

// birdNumber is q's place in birdIDs, from 1.
func birdNumber(q question) int {
	bird, _ := birdQuestions()
	for i := range bird {
		if bird[i].text == q.text {
			return i + 1
		}
	}
	return 0
}
