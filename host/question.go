package host

import "strings"

const (
	diffFence = "```diff"
	endFence  = "```"
)

// FenceDiff marks diff, the changed lines in an approval's question, so a
// browser can color them. Each line starts with "  - " or "  + ". An
// ApprovalRenderer or an ApprovalChooser puts the result on lines of its own.
// Indent any file content outside the fence, so that no line of it can look
// like a fence. PlainQuestion takes the marks out again.
func FenceDiff(diff string) string {
	return diffFence + "\n" + strings.TrimRight(diff, "\n") + "\n" + endFence + "\n"
}

// PlainQuestion returns a question without FenceDiff's marks, for a terminal.
// Other text, with an unfinished fence too, comes back unchanged.
func PlainQuestion(message string) string {
	if !strings.Contains(message, diffFence) {
		return message
	}
	lines := strings.Split(message, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		if lines[i] == diffFence {
			if end := indexFrom(lines, i+1, endFence); end > 0 {
				out = append(out, lines[i+1:end]...)
				i = end
				continue
			}
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n")
}

func indexFrom(lines []string, from int, want string) int {
	for i := from; i < len(lines); i++ {
		if lines[i] == want {
			return i
		}
	}
	return -1
}
