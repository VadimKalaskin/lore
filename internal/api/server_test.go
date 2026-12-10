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
