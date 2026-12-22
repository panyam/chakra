package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDemos(t *testing.T) {
	demos, err := parseDemos(strings.NewReader("# a comment\n\nweb  http://localhost:1/  the web demo, on :1\nbare http://x/\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []demo{{Name: "web", URL: "http://localhost:1/", Note: "the web demo, on :1"}, {Name: "bare", URL: "http://x/"}}
	if len(demos) != len(want) {
		t.Fatalf("demos = %+v", demos)
	}
	for i := range want {
		if demos[i] != want[i] {
			t.Errorf("demos[%d] = %+v, want %+v", i, demos[i], want[i])
		}
	}
	if _, err := parseDemos(strings.NewReader("lonely\n")); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("err = %v, want one naming line 1", err)
	}
}

// The page marks a demo up when it answers at all, a 405 from an MCP
// endpoint included, and down when nothing listens.
func TestIndexMarksEachDemoUpOrDown(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ok.Close()
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "use POST", http.StatusMethodNotAllowed)
	}))
	defer mcp.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	list := filepath.Join(t.TempDir(), "demos.txt")
	body := "page " + ok.URL + "/ a page\nmcp " + mcp.URL + "/mcp an MCP server\ngone " + gone.URL + "/ stopped\n"
	if err := os.WriteFile(list, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler(list).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	html := rec.Body.String()
	for name, want := range map[string]string{"page": "up", "mcp": "up", "gone": "down"} {
		row := html[strings.Index(html, "<td>"+name+"</td>"):]
		row = row[:strings.Index(row, "</tr>")]
		if !strings.Contains(row, `class="`+want+`"`) {
			t.Errorf("%s row = %s, want %s", name, row, want)
		}
	}
}

func TestTheCheckedInListParses(t *testing.T) {
	f, err := os.Open("../dev/demos.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	demos, err := parseDemos(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(demos) == 0 {
		t.Fatal("scripts/dev/demos.txt lists no demos")
	}
}
