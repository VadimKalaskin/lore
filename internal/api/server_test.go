package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoopbackOnly(t *testing.T) {
	h := loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	cases := []struct {
		host, origin string
		want         int
	}{
		{"127.0.0.1:7777", "", http.StatusTeapot},
		{"localhost:7777", "http://localhost:7777", http.StatusTeapot},
		{"[::1]:7777", "", http.StatusTeapot},
		{"evil.example:7777", "", http.StatusForbidden},
		{"127.0.0.1:7777", "https://evil.example", http.StatusForbidden},
		{"127.0.0.1.nip.io:7777", "", http.StatusForbidden},
		{"127.0.0.1:7777", "null", http.StatusForbidden},
		// Container setup (ADR-0007): the host publishes the port on its
		// loopback, so host clients still send a loopback Host; requests
		// addressed to the container or bridge IP are refused.
		{"127.0.0.1:17777", "http://127.0.0.1:17777", http.StatusTeapot},
		{"0.0.0.0:7777", "", http.StatusForbidden},
		{"172.17.0.2:7777", "", http.StatusForbidden},
		{"lore:7777", "", http.StatusForbidden},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("host %q origin %q: got %d, want %d", c.host, c.origin, w.Code, c.want)
		}
	}
}
