package analyst

// question is one case: what the user asks, the query whose rows count as
// right, and the words or numbers the report must state, any one of them.
// A number in says matches to within 0.01.
type question struct {
	text string
	gold string
	says []string
	// trap names what trips a model on this question, for the README and
	// the scripted model.
	trap string
}

// ask is the question as the user asks it, with its BIRD evidence when it
// has some.
func (q question) ask() string {
	if h := birdHints[q.text]; h != "" {
		return q.text + "\nHint: " + h
	}
	return q.text
}

// The traps.
const (
	coded   = "coded value"     // a value stored as a code, or in upper case with a code
	cased   = "code case"       // a member's plan code is sometimes lower case
	dates   = "date format"     // members.joined is DD/MM/YYYY, and so are March and April's trips
	typed   = "typed variants"  // a repair issue typed with stray case or a trailing space
	renamed = "renamed station" // Kings Cross has two ids
	nulls   = "NULL meaning"    // a NULL that means something, or NOT IN over NULLs
	ratio   = "integer ratio"   // a share that integer division rounds to 0
	cents   = "cents"           // fares are in cents
	plain   = "plain"           // a join and a count, no trap
)

// ts is col as a YYYY-MM-DD HH:MM:SS timestamp. March and April's trips
// are written DD/MM/YYYY HH:MM.
func ts(col string) string {
	return "(CASE WHEN " + col + " LIKE '__/__/____%' THEN substr(" + col + ", 7, 4) || '-' || substr(" + col + ", 4, 2) || '-' || substr(" + col + ", 1, 2) || ' ' || substr(" + col + ", 12, 5) || ':00' ELSE " + col + " END)"
}

// questions are the eval. Each gold query was checked against the fixture.
var questions = []question{
	{"How many trips started at stations in the Old Town district?",
		`SELECT COUNT(*) FROM trips t JOIN stations s ON s.id = t.start_station WHERE s.district = 'OLD TOWN (OT)'`,
		[]string{"568"}, coded},
	{"How many trips were taken on electric bikes in July 2025?",
		`SELECT COUNT(*) FROM trips t JOIN bikes b ON b.id = t.bike_id WHERE b.kind = 'E' AND t.started_at LIKE '2025-07-%'`,
		[]string{"61"}, coded},
	{"What percentage of trips were taken by walk-up riders, who have no membership? Round to two decimal places.",
		`SELECT ROUND(100.0 * SUM(member_id IS NULL) / COUNT(*), 2) FROM trips`,
		[]string{"29.34"}, ratio},
	{"Which station had the most trips end there? Give its name.",
		`SELECT s.name FROM trips t JOIN stations s ON s.id = t.end_station GROUP BY s.name ORDER BY COUNT(*) DESC LIMIT 1`,
		[]string{"Union Bridge"}, plain},
	{"How many members on the student plan joined in 2024?",
		`SELECT COUNT(*) FROM members WHERE UPPER(plan) = 'S' AND substr(joined, 7, 4) = '2024'`,
		[]string{"11"}, cased},
	{"What was the average length of a trip by an annual member in June 2025, in minutes, rounded to one decimal place? Leave out trips whose bike was never docked.",
		`SELECT ROUND(AVG((julianday(ended_at) - julianday(started_at)) * 1440), 1) FROM trips t JOIN members m ON m.id = t.member_id WHERE UPPER(m.plan) = 'A' AND t.ended_at IS NOT NULL AND t.started_at LIKE '2025-06-%'`,
		[]string{"26.1"}, cased},
	{"How much did walk-up riders pay in fares in August 2025, in dollars?",
		`SELECT SUM(fare_cents) / 100.0 FROM trips WHERE member_id IS NULL AND started_at LIKE '2025-08-%'`,
		[]string{"203.35"}, cents},
	{"Which bike has had the most repairs? Give its id.",
		`SELECT bike_id FROM repairs GROUP BY bike_id ORDER BY COUNT(*) DESC LIMIT 1`,
		[]string{"14"}, plain},
	{"How many electric bikes have a repair that is still open?",
		`SELECT COUNT(DISTINCT r.bike_id) FROM repairs r JOIN bikes b ON b.id = r.bike_id WHERE b.kind = 'E' AND r.fixed IS NULL`,
		[]string{"2"}, coded},
	{"Which district had the most trips start there on a Saturday or Sunday?",
		`SELECT s.district FROM trips t JOIN stations s ON s.id = t.start_station WHERE strftime('%w', ` + ts("t.started_at") + `) IN ('0', '6') GROUP BY s.district ORDER BY COUNT(*) DESC LIMIT 1`,
		[]string{"Harbour"}, dates},
	{"How many trips ended at the station they started from?",
		`SELECT COUNT(*) FROM trips WHERE start_station = end_station`,
		[]string{"870"}, plain},
	{"Which kind of bike has the highest average fare per trip?",
		`SELECT b.kind FROM trips t JOIN bikes b ON b.id = t.bike_id GROUP BY b.kind ORDER BY AVG(t.fare_cents) DESC LIMIT 1`,
		[]string{"cargo", "C"}, coded},
	{"How many members took no trips at all?",
		`SELECT COUNT(*) FROM members WHERE id NOT IN (SELECT member_id FROM trips WHERE member_id IS NOT NULL)`,
		[]string{"4"}, nulls},
	{"In which month of 2025 did members on the monthly plan pay the most in fares? Give the month's number.",
		`SELECT CAST(strftime('%m', ` + ts("t.started_at") + `) AS INTEGER) FROM trips t JOIN members m ON m.id = t.member_id WHERE UPPER(m.plan) = 'M' GROUP BY 1 ORDER BY SUM(t.fare_cents) DESC LIMIT 1`,
		[]string{"5", "May"}, cased},
	{"What percentage of trips by members born before 1970 were on electric bikes? Round to two decimal places.",
		`SELECT ROUND(100.0 * SUM(b.kind = 'E') / COUNT(*), 2) FROM trips t JOIN members m ON m.id = t.member_id JOIN bikes b ON b.id = t.bike_id WHERE m.birth_year < 1970`,
		[]string{"26.61"}, ratio},
	{"On average, how many days did it take to fix a flat tyre? Round to two decimal places, and leave out repairs not yet fixed.",
		`SELECT ROUND(AVG(julianday(fixed) - julianday(reported)), 2) FROM repairs WHERE LOWER(TRIM(issue)) = 'flat tyre' AND fixed IS NOT NULL`,
		[]string{"3.23"}, typed},
	{"How many trips started in April 2025?",
		`SELECT COUNT(*) FROM trips t WHERE ` + ts("t.started_at") + ` LIKE '2025-04-%'`,
		[]string{"158"}, dates},
	{"How many trips started at Kings Cross station in 2025?",
		`SELECT COUNT(*) FROM trips t JOIN stations s ON s.id = t.start_station WHERE s.name = 'Kings Cross'`,
		[]string{"104"}, renamed},
	{"How many repairs were for brakes?",
		`SELECT COUNT(*) FROM repairs WHERE LOWER(TRIM(issue)) = 'brakes'`,
		[]string{"26"}, typed},
	{"How many trips did members on the student plan take from January to March 2025?",
		`SELECT COUNT(*) FROM trips t JOIN members m ON m.id = t.member_id WHERE UPPER(m.plan) = 'S' AND ` + ts("t.started_at") + ` BETWEEN '2025-01-01' AND '2025-03-31 23:59:59'`,
		[]string{"48"}, cased},
}
