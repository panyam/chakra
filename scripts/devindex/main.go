// Command devindex serves the page make dev opens on :8088. It lists each
// demo in scripts/dev/demos.txt with its address and note, and checks
// whether each one answers. A demo is up when its URL gives any HTTP
// response, so an MCP endpoint that refuses a GET still counts (#652).
//
// Usage: go run ./scripts/devindex [-addr :8088] [-demos scripts/dev/demos.txt]
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type demo struct {
	Name, URL, Note string
	Up              bool
}

// parseDemos reads one demo per line: a name, a URL, then the note. Blank
// lines and lines starting with # are skipped.
func parseDemos(r io.Reader) ([]demo, error) {
	var out []demo
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			return nil, fmt.Errorf("line %d: want a name and a URL, got %q", n, line)
		}
		out = append(out, demo{Name: f[0], URL: f[1], Note: strings.Join(f[2:], " ")})
	}
	return out, sc.Err()
}

// probe marks each demo up when its URL answers within timeout.
func probe(ctx context.Context, demos []demo, timeout time.Duration) {
	client := &http.Client{
		Timeout: timeout,
		// A redirect is an answer, so don't follow it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var wg sync.WaitGroup
	for i := range demos {
		wg.Add(1)
		go func(d *demo) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.URL, nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			resp.Body.Close()
			d.Up = true
		}(&demos[i])
	}
	wg.Wait()
}

var page = template.Must(template.New("index").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta http-equiv="refresh" content="5">
<title>chakra demos</title>
<style>
body { font: 15px/1.5 system-ui, sans-serif; margin: 2rem; color: #222; }
table { border-collapse: collapse; }
td, th { padding: .4rem .9rem; text-align: left; border-bottom: 1px solid #ddd; }
.up { color: #1a7f37; } .down { color: #b42318; }
</style></head><body>
<h1>chakra demos</h1>
<p>make dev runs these. The page checks each one every 5 seconds. A demo shows down while it rebuilds.</p>
<table>
<tr><th>demo</th><th>address</th><th></th><th>what it is</th></tr>
{{range .}}<tr><td>{{.Name}}</td><td><a href="{{.URL}}">{{.URL}}</a></td>
<td class="{{if .Up}}up">up{{else}}down">down{{end}}</td><td>{{.Note}}</td></tr>
{{end}}</table></body></html>
`))

func handler(path string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := os.Open(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		demos, err := parseDemos(f)
		f.Close()
		if err != nil {
			http.Error(w, path+": "+err.Error(), http.StatusInternalServerError)
			return
		}
		probe(r.Context(), demos, time.Second)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page.Execute(w, demos)
	})
}

func main() {
	addr := flag.String("addr", "localhost:8088", "address to serve the index on")
	path := flag.String("demos", "scripts/dev/demos.txt", "the list of demos, read again on each request")
	flag.Parse()
	fmt.Printf("devindex: the demos are listed on http://%s/\n", *addr)
	log.Fatal(http.ListenAndServe(*addr, handler(*path)))
}
