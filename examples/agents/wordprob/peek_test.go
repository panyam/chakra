//go:build peek

package wordprob

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestPeek(t *testing.T) {
	ps, _ := problems()
	sp, _ := pool()
	emb, q, _ := embedderFromEnv()
	x, err := newExamples(context.Background(), emb, q, sp)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(".cal/examples.journal")
	type rec struct {
		Key    struct{ Case int }
		Report struct {
			Pass   bool
			Answer string
			Scores []struct{ Detail, Want string }
		}
	}
	byCase := map[int][]rec{}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<22)
	for sc.Scan() {
		var r rec
		json.Unmarshal(sc.Bytes(), &r)
		byCase[r.Key.Case] = append(byCase[r.Key.Case], r)
	}
	copied, wrong := 0, 0
	for i := range ps {
		near, _, _ := x.nearest(context.Background(), ps[i].Question, examplesShown)
		var exAns []string
		for _, n := range near {
			exAns = append(exAns, n.Answer)
		}
		for _, r := range byCase[i] {
			if r.Report.Pass {
				continue
			}
			wrong++
			got, _ := answerOf(r.Report.Answer)
			for _, a := range exAns {
				if a == strings.TrimSuffix(strings.TrimSuffix(fmtNum(got), ".0"), "") {
					copied++
				}
			}
			t.Logf("#%d want %s got %v examples %v out %d chars", i, ps[i].Answer, got, exAns, len(r.Report.Answer))
		}
	}
	t.Logf("wrong %d, answer equals an example's answer %d", wrong, copied)
}

func fmtNum(v float64) string { b, _ := json.Marshal(v); return string(b) }
