// Package wordprob is the thinking mission's first checked task (#385, #395):
// 50 grade-school word problems from GSM8K, each with one numeric answer that
// code checks exactly. Its ladder has one step for now, the bare model, so
// `make calibrate` can measure pass@1 against pass@k before any thinking
// primitive gets built on it.
package wordprob

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/panyam/chakra/eval"
)

// Instructions is the agent's system prompt.
const Instructions = "Solve the word problem. Work it out step by step if that helps, then end with a last line of the form \"Answer: <number>\", with the number alone: no units, no commas."

//go:embed testdata/gsm8k.jsonl
var problemsJSONL []byte

// mathJSONL is 50 MATH competition problems at levels 3 to 5 with integer
// answers, the harder set #385's calibration asked for once GSM8K left the
// larger models no room.
//
//go:embed testdata/math.jsonl
var mathJSONL []byte

// problem is one case: the question, and the number that answers it.
type problem struct {
	ID       int    `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func problems() ([]problem, error) { return readProblems(problemsJSONL, "gsm8k.jsonl") }

func mathProblems() ([]problem, error) { return readProblems(mathJSONL, "math.jsonl") }

func readProblems(raw []byte, name string) ([]problem, error) {
	var out []problem
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		var p problem
		if err := json.Unmarshal(sc.Bytes(), &p); err != nil {
			return nil, fmt.Errorf("wordprob: testdata/%s: %w", name, err)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}

// Ladder is wordprob's steps over its 50 problems. "bare" is the model
// alone, the arm #385 calibrates. #386 adds the steps after it.
func Ladder() eval.Ladder {
	ps, err := problems()
	if err != nil {
		panic(err)
	}
	return ladderOver("wordprob", ps)
}

// MathLadder is the same steps over 50 MATH problems, levels 3 to 5. Run
// it with make calibrate LADDER=math.
func MathLadder() eval.Ladder {
	ps, err := mathProblems()
	if err != nil {
		panic(err)
	}
	return ladderOver("wordprob math", ps)
}

func ladderOver(name string, ps []problem) eval.Ladder {
	var cs []eval.SuiteCase
	for _, p := range ps {
		cs = append(cs, eval.Single(eval.Case{Name: p.Question, Input: p.Question}, answerScorer(p.Answer), eval.NoError()))
	}
	return eval.Ladder{
		Name:  name,
		Steps: []eval.Step{{Name: "bare"}},
		Cases: cs,
	}
}

var (
	answerLine = regexp.MustCompile(`(?im)^\W*answer\W*[:=]\s*(.+)$`)
	number     = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)
)

// answerOf is the number an answer gives: the last number on its last
// "Answer:" line, or the last number in the text when it has no such line.
// It reports false when the text holds no number.
func answerOf(text string) (float64, bool) {
	if ms := answerLine.FindAllStringSubmatch(text, -1); len(ms) > 0 {
		text = ms[len(ms)-1][1]
	}
	ns := number.FindAllString(text, -1)
	if len(ns) == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(ns[len(ns)-1], ",", ""), 64)
	return f, err == nil
}

// answerScorer passes an answer whose number equals want.
func answerScorer(want string) eval.Scorer {
	w, _ := strconv.ParseFloat(want, 64)
	return scorer(func(r eval.Result) eval.Score {
		s := eval.Score{Name: "Answer", Want: want}
		if r.Turn == nil {
			s.Detail = "no answer"
			return s
		}
		got, ok := answerOf(r.Turn.Text)
		switch {
		case !ok:
			s.Detail = "no number in the answer"
		case math.Abs(got-w) > 1e-6:
			s.Detail = "answered " + strconv.FormatFloat(got, 'f', -1, 64)
		default:
			s.Pass, s.Value = true, 1
		}
		return s
	})
}

type scorer func(eval.Result) eval.Score

func (f scorer) Score(r eval.Result) eval.Score { return f(r) }
