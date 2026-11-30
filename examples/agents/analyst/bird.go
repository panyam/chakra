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
		BirdQuestionsFile:           "926af2a0d1b47e5d0d15a7aa8a34d4721007f4550a881555b6a89496b54a2606",
		"california_schools.sqlite": "c0903eec662e63068fd1d14403d3d6c1d473287fc10c4356333ea58f878db983",
	}
}

// birdIDs are the mini-dev questions the bird ladder asks, all on
// california_schools. Each returns at most 50 rows in under a second, so
// run_sql shows the whole answer and the query timeout never ends a gold
// query.
var birdIDs = []int{0, 2, 3, 4, 5, 6, 7, 8, 10, 12, 14, 16, 17, 22, 25, 26, 30, 31, 33, 39}

// birdDB is the database the bird ladder's questions use.
const birdDB = "california_schools"

// BirdInstructions replaces analyst's Spoke instructions on the bird
// ladder.
const BirdInstructions = "You answer questions about California's schools, from a SQLite database of the state's school directory, its free and reduced-price meal counts and its SAT scores. Use the run_sql tool to explore the data and to run your queries. Don't answer from memory.\n" +
	"End your answer with the final query in a ```sql block, then a report of one to three sentences that states the answer.\n" +
	"The final query returns only what the question asks for, in the order it asks."

var (
	birdOnce  sync.Once
	birdQs    []question
	birdHints = map[string]string{}
	birdErr   error
)

// birdQuestions loads the bird ladder's questions from BirdDir, once.
func birdQuestions() ([]question, error) {
	birdOnce.Do(func() { birdQs, birdErr = readBird(BirdDir()) })
	return birdQs, birdErr
}

func readBird(dir string) ([]question, error) {
	f, err := os.Open(filepath.Join(dir, BirdQuestionsFile))
	if err != nil {
		return nil, fmt.Errorf("analyst: the bird ladder needs BIRD mini-dev in %s. Run make fetch-bird in examples/agents/analyst: %w", dir, err)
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
		if r.DB != birdDB || !slices.Contains(birdIDs, r.ID) {
			continue
		}
		byID[r.ID] = question{text: r.Question, gold: r.SQL, trap: "bird"}
		birdHints[r.Question] = r.Evidence
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	var qs []question
	for _, id := range birdIDs {
		q, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("analyst: BIRD question %d is missing from %s", id, BirdQuestionsFile)
		}
		qs = append(qs, q)
	}
	return qs, nil
}

// BirdLadder runs analyst's steps over the BIRD mini-dev questions on
// california_schools (#425), traps someone else wrote, on a schema of 89
// columns. Its files come from make fetch-bird. A question whose gold
// answer is one value is also graded on the report.
func BirdLadder(ctx context.Context) (eval.Ladder, func(), error) {
	qs, err := birdQuestions()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	d, err := openFile(filepath.Join(BirdDir(), birdDB+".sqlite"))
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	for i, q := range qs {
		want, err := d.query(ctx, q.gold)
		if err != nil {
			d.close()
			return eval.Ladder{}, nil, fmt.Errorf("analyst: BIRD gold query %d: %w", birdIDs[i], err)
		}
		if len(want.vals) == 1 && len(want.cols) == 1 {
			qs[i].says = []string{cell(want.vals[0][0])}
		}
	}
	return ladderOn(ctx, d, "analyst-bird", BirdInstructions, qs)
}
