package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestLinkAddresses(t *testing.T) {
	ip := func(s string) net.Addr { return &net.IPNet{IP: net.ParseIP(s)} }
	ifaces := []iface{
		{"lo0", []net.Addr{ip("127.0.0.1")}},
		{"utun4", []net.Addr{ip("10.8.0.2")}},
		{"en0", []net.Addr{ip("fe80::1"), ip("192.168.1.5")}},
		{"docker0", []net.Addr{ip("172.17.0.1")}},
	}
	public := []string{"https://devbox.example.com"}
	for addr, want := range map[string][]string{
		":8090":          {"http://192.168.1.5:8090/", "http://10.8.0.2:8090/", "https://devbox.example.com"},
		"10.8.0.2:8090":  {"http://10.8.0.2:8090/", "https://devbox.example.com"},
		"localhost:8090": {"https://devbox.example.com"},
		"127.0.0.1:8090": {"https://devbox.example.com"},
	} {
		if got := linkAddresses(addr, 8090, ifaces, net.ParseIP("192.168.1.5"), public); !slices.Equal(got, want) {
			t.Errorf("linkAddresses(%q) = %v, want %v", addr, got, want)
		}
	}
	if got := linkAddresses(":8090", 8090, ifaces, nil, nil); !slices.Equal(got, []string{"http://10.8.0.2:8090/", "http://192.168.1.5:8090/"}) {
		t.Errorf("without a main network: %v", got)
	}
}

func TestPublicURLs(t *testing.T) {
	var p publicURLs
	for _, bad := range []string{"devbox.example.com", "ftp://x", "https://", "https://x.com/agent", "https://x.com/?a=1"} {
		if err := p.Set(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	t.Setenv("AGENTWEB_PUBLIC_URL", "https://a.example.com/, http://b.example.com:81")
	if err := p.fromEnv(); err != nil || !slices.Equal(p, []string{"https://a.example.com", "http://b.example.com:81"}) {
		t.Errorf("from the environment: %v, %v", p, err)
	}
	p = publicURLs{"https://flag.example.com"}
	if err := p.fromEnv(); err != nil || len(p) != 1 {
		t.Errorf("the flag should win: %v, %v", p, err)
	}
}

// A page opened at the public address calls the API from that origin.
func TestAPublicURLMayCallTheAPI(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for _, c := range []struct {
		public []string
		want   int
	}{{[]string{"https://devbox.example.com"}, http.StatusTeapot}, {nil, http.StatusForbidden}} {
		r := httptest.NewRequest("POST", "/chakra.web.v1.HostService/GetStatus", strings.NewReader("{}"))
		r.Host = "devbox.example.com"
		r.Header.Set("Origin", "https://devbox.example.com")
		w := httptest.NewRecorder()
		guarded(api, "", "", c.public).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("public %v: status %d, want %d", c.public, w.Code, c.want)
		}
	}
}
