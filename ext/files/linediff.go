package files

import "strings"

// lineChange says lines [aStart,aEnd) of an old text became lines
// [bStart,bEnd) of a new one. Lines count from 0. An insert has aStart equal to
// aEnd, and a delete has bStart equal to bEnd.
type lineChange struct {
	aStart, aEnd int
	bStart, bEnd int
}

// maxDiffCells caps the table lineChanges fills. It is about 1000 changed lines
// against 1000. Past it, everything between the first and last difference
// counts as one change. That is still true of the two texts, and only makes an
// edit in between look like a conflict.
const maxDiffCells = 1 << 20

// lineChanges lists the differences between two texts, line by line and in
// order. Every line outside a change is the same in both, newline included.
// So a last line that gains a newline is a changed line.
func lineChanges(a, b []string) []lineChange {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	endA, endB := len(a), len(b)
	for endA > pre && endB > pre && a[endA-1] == b[endB-1] {
		endA, endB = endA-1, endB-1
	}
	if pre == endA && pre == endB {
		return nil
	}
	n, m := endA-pre, endB-pre
	if n == 0 || m == 0 || n > maxDiffCells/m {
		return []lineChange{{pre, endA, pre, endB}}
	}

	// common[i][j] is how many lines a[pre+i:endA] and b[pre+j:endB] share, in
	// order.
	common := make([][]int32, n+1)
	cells := make([]int32, (n+1)*(m+1))
	for i := range common {
		common[i] = cells[i*(m+1) : (i+1)*(m+1)]
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[pre+i] == b[pre+j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}

	var out []lineChange
	for i, j := 0, 0; i < n || j < m; {
		if i < n && j < m && a[pre+i] == b[pre+j] {
			i, j = i+1, j+1
			continue
		}
		c := lineChange{aStart: pre + i, bStart: pre + j}
		for (i < n || j < m) && (i == n || j == m || a[pre+i] != b[pre+j]) {
			if j == m || i < n && common[i+1][j] >= common[i][j+1] {
				i++
			} else {
				j++
			}
		}
		c.aEnd, c.bEnd = pre+i, pre+j
		out = append(out, c)
	}
	return out
}

// splitLines splits text after each newline, so joining the lines gives text
// back. Empty text has no lines.
func splitLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
