package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func startDemo(t *testing.T) string {
	t.Helper()
	requests := session()
	s, err := newDemo(t.Context(), scripted{requests: requests}, requests)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.handler())
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		s.app.Close()
	})
	return srv.URL
}

func post(t *testing.T, url, body, origin string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// waitFor reads the event stream until a state passes ok.
func waitFor(t *testing.T, url string, ok func(state) bool) {
	t.Helper()
	res, err := http.Get(url + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		data, isData := strings.CutPrefix(sc.Text(), "data: ")
		if !isData {
			continue
		}
		var st state
		if err := json.Unmarshal([]byte(data), &st); err != nil {
			t.Fatal(err)
		}
		if ok(st) {
			return
		}
	}
	t.Fatal("the stream ended first")
}

func TestThePageShowsBothSidesEdits(t *testing.T) {
	url := startDemo(t)
	if code := post(t, url+"/edit", `{"op":"set_prop","id":"screen","prop":"title","value":"Mine"}`, ""); code != http.StatusNoContent {
		t.Fatalf("the user's edit got %d", code)
	}
	waitFor(t, url, func(s state) bool { return strings.Contains(s.HTML, "<h1>Mine</h1>") })
	say, _ := json.Marshal(map[string]string{"say": session()[0].say})
	if code := post(t, url+"/ask", string(say), ""); code != http.StatusAccepted {
		t.Fatalf("the request got %d", code)
	}
	waitFor(t, url, func(s state) bool { return !s.Busy && strings.Contains(s.HTML, `data-id="email"`) })
}

func TestTheServerRefusesBadPosts(t *testing.T) {
	url := startDemo(t)
	for _, tc := range []struct {
		name, body, origin string
		want               int
	}{
		{"an edit outside the catalog", `{"op":"set_prop","id":"screen","prop":"color","value":"red"}`, "", http.StatusUnprocessableEntity},
		{"another site's page", `{"op":"set_prop","id":"screen","prop":"title","value":"x"}`, "https://evil.example", http.StatusForbidden},
	} {
		if got := post(t, url+"/edit", tc.body, tc.origin); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
