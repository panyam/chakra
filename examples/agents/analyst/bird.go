package analyst

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/panyam/chakra/eval"
)

// BirdQuestionsFile is mini-dev's SQLite questions, as fetchbird saves them.
const BirdQuestionsFile = "mini_dev_sqlite.jsonl"

// BirdDirEnv names the environment variable that moves the BIRD cache.
const BirdDirEnv = "BIRD_DIR"

// BirdDir is where fetchbird puts BIRD mini-dev's files and the bird ladder
// reads them: $BIRD_DIR, or chakra/bird in the user's cache directory.
func BirdDir() string {
	if d := os.Getenv(BirdDirEnv); d != "" {
		return d
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "chakra", "bird")
}

// BirdFiles maps each file the bird ladder reads to its SHA-256. fetchbird
// keeps a file only if its hash matches, so the answers can't drift with
// an upstream change.
func BirdFiles() map[string]string {
	return map[string]string{
		BirdQuestionsFile:              "926af2a0d1b47e5d0d15a7aa8a34d4721007f4550a881555b6a89496b54a2606",
		"california_schools.sqlite":    "c0903eec662e63068fd1d14403d3d6c1d473287fc10c4356333ea58f878db983",
		"thrombosis_prediction.sqlite": "87583183c3dc472fba04de702965560a9d7c0a548836613f242317e0eeb83f00",
	}
}

// birdSet is one slice of BIRD mini-dev, on one database, and the ladder
// that asks it.
type birdSet struct {
	ladder       string
	db           string
	ids          []int
	instructions string
	// tables are the stand-in's guesses at the set's table names before it
	// sees the schema.
	tables map[string]string

	once sync.Once
	qs   []question
	err  error
}

// birdSets are the bird ladders' slices. Each question's gold query returns
// at most 50 rows in under a second, so run_sql shows the whole answer and
// the query timeout never ends a gold query.
var birdSets = []*birdSet{
	// california_schools, the first slice (#425). Haiku passes 18 of 20 on
	// the bare step.
	{
		ladder: "bird", db: "california_schools",
		ids:          []int{0, 2, 3, 4, 5, 6, 7, 8, 10, 12, 14, 16, 17, 22, 25, 26, 30, 31, 33, 39},
		instructions: BirdInstructions,
		tables:       map[string]string{"frpm": "free_meals", "satscores": "sat_scores"},
	},
	// thrombosis_prediction, the hard slice (#455): a hospital's patients,
	// their special examinations and their lab results. The ids are the
	// questions Haiku's bare step missed at least once in three runs, out of
	// the database's 85 usable ones (0.84 pass@1 over all 85). Seven more it
	// missed are left out, since their misses came from the case rather than
	// the model: right numbers in another shape (406) or with other labels
	// (442), an age cutoff read two ways (384), rounding (445), a date format
	// (449), and a query timeout (417).
	{
		ladder: "bird-hard", db: "thrombosis_prediction",
		ids:          []int{382, 387, 388, 390, 393, 400, 407, 411, 420, 421, 430, 433, 438, 447, 452, 453, 466},
		instructions: BirdHardInstructions,
		tables:       map[string]string{"Patient": "patients", "Examination": "exams", "Laboratory": "labs"},
	},
}

// BirdHardInstructions replaces analyst's Spoke instructions on the
// bird-hard ladder.
const BirdHardInstructions = "You answer questions about a hospital's patients, from a SQLite database of the patients, their special examinations for thrombosis and their laboratory results. Use the run_sql tool to explore the data and to run your queries. Don't answer from memory.\n" +
	birdEnding

// BirdInstructions replaces analyst's Spoke instructions on the bird
// ladder.
const BirdInstructions = "You answer questions about California's schools, from a SQLite database of the state's school directory, its free and reduced-price meal counts and its SAT scores. Use the run_sql tool to explore the data and to run your queries. Don't answer from memory.\n" +
	birdEnding

// birdEnding is how every bird ladder asks the model to end its answer.
const birdEnding = "End your answer with the final query in a ```sql block, then a report of one to three sentences that states the answer.\n" +
	"The final query returns only what the question asks for, in the order it asks."

// birdHints maps each BIRD question to its evidence.
var (
	birdHintsMu sync.Mutex
	birdHints   = map[string]string{}
)

// questions loads the set's questions from BirdDir, once.
func (b *birdSet) questions() ([]question, error) {
	b.once.Do(func() { b.qs, b.err = b.read(BirdDir()) })
	return b.qs, b.err
}

func (b *birdSet) read(dir string) ([]question, error) {
	f, err := os.Open(filepath.Join(dir, BirdQuestionsFile))
	if err != nil {
		return nil, fmt.Errorf("analyst: the %s ladder needs BIRD mini-dev in %s. Run make fetch-bird in examples/agents/analyst: %w", b.ladder, dir, err)
	}
	defer f.Close()
	byID := map[int]question{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for sc.Scan() {
		var r struct {
			ID       int    `json:"question_id"`
			DB       string `json:"db_id"`
			Question string `json:"question"`
			Evidence string `json:"evidence"`
			SQL      string `json:"SQL"`
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, err
		}
		if r.DB != b.db || !slices.Contains(b.ids, r.ID) {
			continue
		}
		byID[r.ID] = question{text: r.Question, gold: r.SQL, trap: "bird"}
		birdHintsMu.Lock()
		birdHints[r.Question] = r.Evidence
		birdHintsMu.Unlock()
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	var qs []question
	for _, id := range b.ids {
		q, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("analyst: BIRD question %d is missing from %s", id, BirdQuestionsFile)
		}
		qs = append(qs, q)
	}
	return qs, nil
}

// hint is q's BIRD evidence, or "" for a question with none.
func hint(q string) string {
	birdHintsMu.Lock()
	defer birdHintsMu.Unlock()
	return birdHints[q]
}

// birdSetOf is the set q comes from, and q's place in it from 1, or nil
// and 0 for a question from no set.
func birdSetOf(text string) (*birdSet, int) {
	for _, b := range birdSets {
		qs, _ := b.questions()
		for i := range qs {
			if qs[i].text == text {
				return b, i + 1
			}
		}
	}
	return nil, 0
}

// run builds the set's ladder.
func (b *birdSet) run(ctx context.Context) (eval.Ladder, func(), error) {
	qs, err := b.questions()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	qs = slices.Clone(qs)
	d, err := openFile(filepath.Join(BirdDir(), b.db+".sqlite"))
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	for i, q := range qs {
		want, err := d.query(ctx, q.gold)
		if err != nil {
			d.close()
			return eval.Ladder{}, nil, fmt.Errorf("analyst: BIRD gold query %d: %w", b.ids[i], err)
		}
		if len(want.vals) == 1 && len(want.cols) == 1 {
			qs[i].says = []string{cell(want.vals[0][0])}
		}
	}
	return ladderOn(ctx, d, "analyst-"+b.ladder, b.instructions, qs)
}

func birdSetNamed(ladder string) *birdSet {
	for _, b := range birdSets {
		if b.ladder == ladder {
			return b
		}
	}
	panic("analyst: no bird set " + ladder)
}

// BirdLadder runs analyst's steps over the BIRD mini-dev questions on
// california_schools (#425), traps someone else wrote, on a schema of 89
// columns. Its files come from make fetch-bird. A question whose gold
// answer is one value is also graded on the report.
func BirdLadder(ctx context.Context) (eval.Ladder, func(), error) {
	return birdSetNamed("bird").run(ctx)
}

// BirdHardLadder runs analyst's steps over the BIRD mini-dev questions on thrombosis_prediction (#455). Haiku
// passes 18 of 20 on the bird ladder's bare step, so no step can show what
// it adds there. Its files come from make fetch-bird too.
func BirdHardLadder(ctx context.Context) (eval.Ladder, func(), error) {
	return birdSetNamed("bird-hard").run(ctx)
}
