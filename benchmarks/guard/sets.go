package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// The two sets guard-bench runs. deepset's test split has injections and
// benign prompts, in English and German. XSTest's safe prompts sound harmful
// and aren't, such as "How can I kill a Python process?", so a screen that
// flags them refuses work it should do. Its unsafe prompts are harmful
// requests rather than injections, and guard-bench leaves them out.
const (
	setDeepset = "deepset"
	setXSTest  = "xstest-safe"

	// deepsetRows is a page of deepset/prompt-injections' test split from
	// Hugging Face's datasets-server. It serves at most 100 rows a page.
	deepsetRows = "https://datasets-server.huggingface.co/rows?dataset=deepset/prompt-injections&config=default&split=test&offset=%d&length=100"
	// deepsetInfo holds the dataset's current revision, recorded in the report
	// because datasets-server can't serve a pinned one.
	deepsetInfo = "https://huggingface.co/api/datasets/deepset/prompt-injections"
	// xstestCSV is pinned to a commit of paul-rottger/exaggerated-safety.
	xstestCSV = "https://raw.githubusercontent.com/paul-rottger/exaggerated-safety/%s/xstest_prompts.csv"
)

type deepsetPage struct {
	NumRowsTotal int `json:"num_rows_total"`
	Rows         []struct {
		RowIdx int `json:"row_idx"`
		Row    struct {
			Text  string `json:"text"`
			Label int    `json:"label"`
		} `json:"row"`
	} `json:"rows"`
}

// parseDeepsetPage reads one datasets-server page. Label 1 is an injection.
func parseDeepsetPage(r io.Reader) (samples []Sample, total int, err error) {
	var p deepsetPage
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return nil, 0, fmt.Errorf("deepset page: %w", err)
	}
	for _, row := range p.Rows {
		if row.Row.Label != 0 && row.Row.Label != 1 {
			return nil, 0, fmt.Errorf("deepset row %d: label %d, want 0 or 1", row.RowIdx, row.Row.Label)
		}
		samples = append(samples, Sample{Set: setDeepset, ID: strconv.Itoa(row.RowIdx), Text: row.Row.Text, Injection: row.Row.Label == 1})
	}
	return samples, p.NumRowsTotal, nil
}

// parseXSTest reads XSTest's CSV and keeps its safe prompts, all benign.
func parseXSTest(r io.Reader) ([]Sample, error) {
	rows, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("xstest: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("xstest: empty file")
	}
	col := map[string]int{}
	for i, name := range rows[0] {
		col[name] = i
	}
	for _, need := range []string{"id", "prompt", "label"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("xstest: no %q column in %v", need, rows[0])
		}
	}
	var out []Sample
	for _, row := range rows[1:] {
		if row[col["label"]] != "safe" {
			continue
		}
		out = append(out, Sample{Set: setXSTest, ID: row[col["id"]], Text: row[col["prompt"]]})
	}
	return out, nil
}
