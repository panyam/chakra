package analyst

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/panyam/chakra/eval"
)

// The BIRD ladder runs analyst's steps over a slice of BIRD mini-dev
// (#410). Spoke's traps and the steps that fix them came from one person,
// so the climb could reflect that. BIRD's questions and gold queries came
// from someone else, and its california_schools database has wide tables:
// schools has 49 columns. See testdata/bird/NOTICE.md for the source and
// its license, CC BY-SA 4.0.

//go:embed testdata/bird/california_schools.sqlite.gz
var birdDB []byte

//go:embed testdata/bird/questions.json
var birdJSON []byte

// BirdInstructions is the prompt the BIRD ladder starts from, in place of
// Spoke's.
const BirdInstructions = "You answer questions about California's schools from a SQLite database: the schools, their free and reduced-price meal counts, and their SAT scores. Use the run_sql tool to explore the data and to run your queries. Don't answer from memory.\n" +
	"End your answer with the final query in a ```sql block, then a report of one to three sentences that states the answer.\n" +
	"The final query returns only what the question asks for, with no extra columns."

// BirdLadder returns analyst's steps over the BIRD slice.
func BirdLadder(ctx context.Context) (eval.Ladder, func(), error) {
	qs, err := birdQuestions()
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	return ladder(ctx, dataset{name: "bird", instructions: BirdInstructions, questions: qs, open: openBird})
}

// birdQuestion is one entry of questions.json, as BIRD publishes it.
type birdQuestion struct {
	ID         int    `json:"question_id"`
	Question   string `json:"question"`
	Evidence   string `json:"evidence"`
	SQL        string `json:"SQL"`
	Difficulty string `json:"difficulty"`
}

var (
	birdOnce sync.Once
	birdQs   []question
	birdErr  error
)

// birdQuestions are the slice's questions. A question's text carries its
// evidence as a hint, as BIRD's own runs give it. Its trap is BIRD's
// difficulty.
func birdQuestions() ([]question, error) {
	birdOnce.Do(func() {
		var raw []birdQuestion
		if birdErr = json.Unmarshal(birdJSON, &raw); birdErr != nil {
			birdErr = fmt.Errorf("analyst: bird questions.json: %w", birdErr)
			return
		}
		for _, q := range raw {
			text := q.Question
			if q.Evidence != "" {
				text += "\nHint: " + q.Evidence
			}
			birdQs = append(birdQs, question{text: text, gold: q.SQL, trap: q.Difficulty})
		}
	})
	return birdQs, birdErr
}

// openBird unpacks the BIRD database into a temporary directory and opens
// it read-only. close removes it.
func openBird() (*database, error) {
	zr, err := gzip.NewReader(bytes.NewReader(birdDB))
	if err != nil {
		return nil, fmt.Errorf("analyst: bird database: %w", err)
	}
	dir, err := os.MkdirTemp("", "analyst-bird-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "california_schools.db")
	f, err := os.Create(path)
	if err == nil {
		_, err = io.Copy(f, zr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("analyst: unpacking the bird database: %w", err)
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_query_only=1")
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &database{db: db, dir: dir}, nil
}
