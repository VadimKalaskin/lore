package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Ollama defaults.
const (
	// DefaultKeepAlive keeps the model loaded between requests so that query
	// embeddings stay fast (a cold bge-m3 load takes seconds).
	DefaultKeepAlive = "1h"
	// DefaultCooldown is how long the client fails fast after a transport
	// error, so a dead or hung Ollama does not add a timeout to every search.
	DefaultCooldown = 5 * time.Second
)

type backgroundKey struct{}

// Background marks ctx as background indexing: Ollama requests made with it
// carry "X-Lore-Background: 1", so a proxy in front of Ollama can serve
// interactive searches first.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

// Ollama is a client for POST /api/embed. It is safe for concurrent use.
type Ollama struct {
	url       string
	model     string
	keepAlive string
	cooldown  time.Duration
	http      *http.Client
	now       func() time.Time

	mu        sync.Mutex
	downUntil time.Time
}

// OllamaOption configures the client.
type OllamaOption func(*Ollama)

// WithHTTPClient replaces the HTTP client (tests).
func WithHTTPClient(c *http.Client) OllamaOption { return func(o *Ollama) { o.http = c } }

// WithCooldown sets how long to fail fast after a transport error (0 disables).
func WithCooldown(d time.Duration) OllamaOption { return func(o *Ollama) { o.cooldown = d } }

// WithClock overrides time.Now (tests).
func WithClock(now func() time.Time) OllamaOption { return func(o *Ollama) { o.now = now } }

// NewOllama creates a client for baseURL (http://127.0.0.1:11434) and model.
// Callers bound each request with a context deadline.
func NewOllama(baseURL, model string, opts ...OllamaOption) *Ollama {
	o := &Ollama{
		url: strings.TrimRight(baseURL, "/"), model: model, keepAlive: DefaultKeepAlive,
		cooldown: DefaultCooldown, http: &http.Client{Timeout: 60 * time.Second}, now: time.Now,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

type embedRequest struct {
	Model     string   `json:"model"`
	Input     []string `json:"input"`
	Truncate  bool     `json:"truncate"`
	KeepAlive string   `json:"keep_alive,omitempty"`
}

type embedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
}

// Embed implements Embedder. Vectors are L2-normalised.
func (o *Ollama) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if until := o.down(); !until.IsZero() {
		return nil, fmt.Errorf("%w: ollama failed recently, retrying after %s", ErrUnavailable, until.Format(time.TimeOnly))
	}
	vs, err := o.embed(ctx, texts)
	if errors.Is(err, ErrUnavailable) && ctx.Err() == nil || errors.Is(err, context.DeadlineExceeded) {
		o.trip()
	} else if err == nil {
		o.reset()
	}
	return vs, err
}

func (o *Ollama) embed(ctx context.Context, texts []string) ([][]float32, error) {
	body, err := json.Marshal(embedRequest{Model: o.model, Input: texts, Truncate: true, KeepAlive: o.keepAlive})
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if ctx.Value(backgroundKey{}) != nil {
		req.Header.Set("X-Lore-Background", "1")
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %w", ErrUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		// 404 is "model not pulled": a setup problem, not a bad input.
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%w: ollama %s: %s", ErrUnavailable, resp.Status, msg)
		}
		return nil, fmt.Errorf("%w: ollama %s: %s", ErrRejected, resp.Status, msg)
	}
	var out embedResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: decode response: %v", ErrUnavailable, err)
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("%w: ollama returned %d embeddings for %d inputs", ErrUnavailable, len(out.Embeddings), len(texts))
	}
	for i, v := range out.Embeddings {
		if len(v) != Dim {
			return nil, fmt.Errorf("%w: model %s returns %d dimensions, schema needs %d", ErrUnavailable, o.model, len(v), Dim)
		}
		normalize(v)
		out.Embeddings[i] = v
	}
	return out.Embeddings, nil
}

func (o *Ollama) down() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.now().Before(o.downUntil) {
		return o.downUntil
	}
	return time.Time{}
}

func (o *Ollama) trip() {
	if o.cooldown <= 0 {
		return
	}
	o.mu.Lock()
	o.downUntil = o.now().Add(o.cooldown)
	o.mu.Unlock()
}

func (o *Ollama) reset() {
	o.mu.Lock()
	o.downUntil = time.Time{}
	o.mu.Unlock()
}

func normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}
