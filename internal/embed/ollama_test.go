package embed_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/embed"
)

func vec(scale float32) []float32 {
	v := make([]float32, embed.Dim)
	v[0], v[1] = 3*scale, 4*scale
	return v
}

func TestOllamaEmbed(t *testing.T) {
	var header string
	var got struct {
		Model     string   `json:"model"`
		Input     []string `json:"input"`
		Truncate  bool     `json:"truncate"`
		KeepAlive string   `json:"keep_alive"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		header = r.Header.Get("X-Lore-Background")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{vec(1), vec(10)}})
	}))
	defer srv.Close()

	o := embed.NewOllama(srv.URL+"/", "bge-m3")
	vs, err := o.Embed(context.Background(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "bge-m3" || len(got.Input) != 2 || !got.Truncate || got.KeepAlive != embed.DefaultKeepAlive {
		t.Fatalf("request = %+v", got)
	}
	if header != "" {
		t.Fatalf("interactive request marked as background: %q", header)
	}
	if _, err := o.Embed(embed.Background(context.Background()), []string{"a", "b"}); err != nil || header != "1" {
		t.Fatalf("background request header = %q, %v", header, err)
	}
	// Vectors come back L2-normalised.
	for _, v := range vs {
		if math.Abs(float64(v[0])-0.6) > 1e-6 || math.Abs(float64(v[1])-0.8) > 1e-6 {
			t.Fatalf("not normalised: %v %v", v[0], v[1])
		}
	}
}

func TestOllamaErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"bad input", http.StatusBadRequest, `{"error":"bad"}`, embed.ErrRejected},
		{"model missing", http.StatusNotFound, `{"error":"model not found"}`, embed.ErrUnavailable},
		{"server error", http.StatusInternalServerError, `{"error":"boom"}`, embed.ErrUnavailable},
		{"wrong dim", http.StatusOK, `{"embeddings":[[1,2,3]]}`, embed.ErrUnavailable},
		{"count mismatch", http.StatusOK, `{"embeddings":[]}`, embed.ErrUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			_, err := embed.NewOllama(srv.URL, "m", embed.WithCooldown(0)).Embed(context.Background(), []string{"x"})
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestOllamaDownFailsFastDuringCooldown(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{vec(1)}})
	}))
	url := srv.URL
	srv.Close() // connection refused from now on

	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	o := embed.NewOllama(url, "m", embed.WithClock(func() time.Time { return now }))
	ctx := context.Background()
	if _, err := o.Embed(ctx, []string{"x"}); !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	start := time.Now()
	if _, err := o.Embed(ctx, []string{"x"}); !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("cooldown err = %v", err)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("cooldown call was not fast")
	}

	// Timeouts trip the breaker too: a hung Ollama must not slow every search.
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer hung.Close()
	defer close(release)
	o2 := embed.NewOllama(hung.URL, "m", embed.WithClock(func() time.Time { return now }))
	tctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := o2.Embed(tctx, []string{"x"}); !errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("timeout err = %v", err)
	}
	if _, err := o2.Embed(ctx, []string{"x"}); err == nil {
		t.Fatal("breaker did not trip on timeout")
	}
	now = now.Add(embed.DefaultCooldown + time.Second)
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{vec(1)}})
	}))
	defer live.Close()
	o3 := embed.NewOllama(live.URL, "m", embed.WithClock(func() time.Time { return now }))
	if _, err := o3.Embed(ctx, []string{"x"}); err != nil {
		t.Fatal(err)
	}
}
