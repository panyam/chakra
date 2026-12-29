package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOriginGuard(t *testing.T) {
	const api = connectPrefix + "Submit"
	guard := originGuard(newOriginChecker("192.168.1.5"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, tc := range []struct {
		name, path, origin, host string
		want                     int
	}{
		{"own page on localhost", api, "http://localhost:8090", "localhost:8090", http.StatusOK},
		{"own page on 127.0.0.1", api, "http://127.0.0.1:8090", "127.0.0.1:8090", http.StatusOK},
		{"another site", api, "https://evil.example", "localhost:8090", http.StatusForbidden},
		{"curl on localhost", api, "", "localhost:8090", http.StatusOK},
		{"DNS rebinding, no origin", api, "", "evil.example:8090", http.StatusForbidden},
		{"allowed LAN page", api, "http://192.168.1.5:8090", "192.168.1.5:8090", http.StatusOK},
		{"allowed LAN host, no origin", api, "", "192.168.1.5:8090", http.StatusOK},
		{"own page on an address nobody listed", api, "http://10.0.0.7:8090", "10.0.0.7:8090", http.StatusOK},
		{"own page on an IPv6 address", api, "http://[fd00::7]:8090", "[fd00::7]:8090", http.StatusOK},
		{"curl on an address nobody listed", api, "", "10.0.0.7:8090", http.StatusOK},
		{"another site calling an address", api, "https://evil.example", "10.0.0.7:8090", http.StatusForbidden},
		{"another address calling this one", api, "http://10.0.0.8:8090", "10.0.0.7:8090", http.StatusForbidden},
		{"another port on the same address", api, "http://10.0.0.7:9000", "10.0.0.7:8090", http.StatusForbidden},
		{"opaque origin calling an address", api, "null", "10.0.0.7:8090", http.StatusForbidden},
		{"DNS rebinding, same origin", api, "http://evil.example:8090", "evil.example:8090", http.StatusForbidden},
		{"shell is not guarded", "/", "https://evil.example", "evil.example:8090", http.StatusOK},
		{"static is not guarded", "/static/app.js", "", "evil.example:8090", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", tc.path, nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			guard.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

// A page on an allowed origin gets CORS headers and its preflight is
// answered before the token guard. Another site gets none (#314).
func TestCORSFollowsTheOriginGuard(t *testing.T) {
	checker := newOriginChecker()
	h := corsFor(checker, originGuard(checker, tokenGuard("secret", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))))
	for _, tc := range []struct {
		name, method, origin string
		wantCode             int
		wantAllow            string
	}{
		{"preflight from a localhost page", "OPTIONS", "http://localhost:5173", http.StatusNoContent, "http://localhost:5173"},
		{"preflight from another site", "OPTIONS", "https://evil.example", http.StatusNoContent, ""},
		{"call from another site", "POST", "https://evil.example", http.StatusForbidden, ""},
		{"call from a localhost page without the token", "POST", "http://127.0.0.1:5173", http.StatusUnauthorized, "http://127.0.0.1:5173"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, connectPrefix+"Submit", nil)
			req.Host = "localhost:8090"
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Errorf("status %d, want %d", rec.Code, tc.wantCode)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.wantAllow {
				t.Errorf("Access-Control-Allow-Origin %q, want %q", got, tc.wantAllow)
			}
			if tc.wantAllow != "" && !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), tokenHeader) {
				t.Errorf("allowed headers %q must include %s", rec.Header().Get("Access-Control-Allow-Headers"), tokenHeader)
			}
			if tc.wantAllow != "" && !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
				t.Errorf("allowed headers %q must include Authorization", rec.Header().Get("Access-Control-Allow-Headers"))
			}
		})
	}
}

func TestTokenGuardTakesEitherHeader(t *testing.T) {
	h := tokenGuard("secret", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for name, set := range map[string]func(*http.Request){
		"token header": func(r *http.Request) { r.Header.Set(tokenHeader, "secret") },
		"bearer":       func(r *http.Request) { r.Header.Set("Authorization", "Bearer secret") },
	} {
		req := httptest.NewRequest("POST", connectPrefix+"Submit", nil)
		set(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200", name, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", connectPrefix+"Submit", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("a wrong bearer: status %d, want 401", rec.Code)
	}
}
