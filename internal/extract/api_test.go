package extract

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
)

const (
	testKeyEnv = "LORE_TEST_EXTRACT_KEY"
	testKey    = "sk-test-secret-123456"
	// draftsJSON is a valid model answer: one decision quoted from source.
	draftsJSON = `{"drafts":[{"kind":"decision","title":"PG","body":"","confidence":0.9,` +
		`"evidence":"We chose PostgreSQL over MongoDB because the team knows it."}]}`
)

func newTestExtractor(t *testing.T, typ, baseURL string, mod func(*config.ExtractorConfig)) Extractor {
	t.Helper()
	cfg := config.ExtractorConfig{Type: typ, Model: "test-model", BaseURL: baseURL, APIKeyEnv: testKeyEnv}
	if mod != nil {
		mod(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func openAIAnswer(content string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}}})
	return string(b)
}

func anthropicAnswer(text string) string {
	b, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}},
		"stop_reason": "end_turn"})
	return string(b)
}

func TestOpenAISuccess(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, openAIAnswer("```json\n"+draftsJSON+"\n```"))
	}))
	defer srv.Close()

	e := newTestExtractor(t, "openai", srv.URL+"/v1/", nil)
	if e.Name() != "openai" {
		t.Fatalf("name = %q", e.Name())
	}
	drafts, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 1 || drafts[0].Title != "PG" {
		t.Fatalf("drafts = %+v", drafts)
	}
	if auth != "Bearer "+testKey {
		t.Fatalf("authorization = %q", auth)
	}
	if got["model"] != "test-model" || got["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("request = %v", got)
	}
	msgs := got["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	user := msgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(sys, "Allowed kinds:") || !strings.Contains(sys, `"drafts"`) || !strings.Contains(sys, "JSON") {
		t.Fatalf("system prompt lacks instructions or schema:\n%s", sys)
	}
	if !strings.Contains(user, "<source>\n"+source) {
		t.Fatal("source text is not in the user message")
	}
}

func TestOpenAIFallsBackWithoutResponseFormat(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var calls, withFormat atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req["response_format"]; ok {
			withFormat.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"response_format is not supported"}}`)
			return
		}
		_, _ = io.WriteString(w, openAIAnswer(draftsJSON))
	}))
	defer srv.Close()

	e := newTestExtractor(t, "openai", srv.URL, nil)
	in := Input{SourceType: SourceFile, Text: source}
	if d, err := e.Extract(context.Background(), in); err != nil || len(d) != 1 {
		t.Fatalf("first call: %v, %v", d, err)
	}
	if d, err := e.Extract(context.Background(), in); err != nil || len(d) != 1 {
		t.Fatalf("second call: %v, %v", d, err)
	}
	// One rejected attempt, then JSON mode stays off.
	if calls.Load() != 3 || withFormat.Load() != 1 {
		t.Fatalf("calls = %d, with response_format = %d", calls.Load(), withFormat.Load())
	}
}

func TestOpenAIErrors(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var status atomic.Int32
	var body atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := int(status.Load()); s != 200 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(s)
		}
		_, _ = io.WriteString(w, body.Load().(string))
	}))
	defer srv.Close()
	e := newTestExtractor(t, "openai", srv.URL, nil)
	in := Input{SourceType: SourceFile, Text: source}

	cases := []struct {
		status int
		body   string
		want   string
	}{
		{200, openAIAnswer("not json at all"), "decode extractor response"},
		{200, `{"choices":`, "decode response"},
		{200, `{"choices":[]}`, "no choices"},
		{200, `{"choices":[{"message":{"content":"{}"},"finish_reason":"length"}]}`, "truncated"},
		{429, `{"error":{"message":"slow down"}}`, "rate limited (HTTP 429), retry after 7: slow down"},
		{503, `upstream down`, "server error (HTTP 503): upstream down"},
		{401, `{"error":{"message":"Incorrect API key provided: ` + testKey + `"}}`, "authentication failed"},
		{404, `{"error":"model not found"}`, "HTTP 404: model not found"},
	}
	for _, c := range cases {
		status.Store(int32(c.status))
		body.Store(c.body)
		_, err := e.Extract(context.Background(), in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("HTTP %d %q: err = %v, want %q", c.status, c.body, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), testKey) {
			t.Errorf("error leaks the API key: %v", err)
		}
	}
}

func TestOpenAIMissingKey(t *testing.T) {
	t.Setenv(testKeyEnv, "")
	e := newTestExtractor(t, "openai", "https://api.example.com/v1", nil)
	_, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
	if err == nil || !strings.Contains(err.Error(), "$"+testKeyEnv) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenAILoopbackWithoutKey(t *testing.T) {
	t.Setenv(testKeyEnv, "")
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, openAIAnswer(draftsJSON))
	}))
	defer srv.Close()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		t.Fatalf("test server is not on loopback: %s", srv.URL)
	}
	e := newTestExtractor(t, "openai", srv.URL+"/v1", nil)
	d, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
	if err != nil || len(d) != 1 {
		t.Fatalf("drafts = %v, err = %v", d, err)
	}
	if auth.Load().(string) != "" {
		t.Fatalf("authorization sent without a key: %q", auth.Load())
	}
}

func TestAPITimeout(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	for _, typ := range []string{"openai", "anthropic"} {
		e := newTestExtractor(t, typ, srv.URL, func(c *config.ExtractorConfig) { c.Timeout = 50 * time.Millisecond })
		start := time.Now()
		_, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: err = %v, want deadline exceeded", typ, err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%s: timeout not respected", typ)
		}
	}
}

func TestAnthropicSuccess(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var got map[string]any
	var key, version string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		key, version = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, anthropicAnswer(draftsJSON))
	}))
	defer srv.Close()

	// Both the bare host and a base URL ending in /v1 reach /v1/messages.
	for _, base := range []string{srv.URL, srv.URL + "/v1"} {
		e := newTestExtractor(t, "anthropic", base, nil)
		if e.Name() != "anthropic" {
			t.Fatalf("name = %q", e.Name())
		}
		d, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: source})
		if err != nil || len(d) != 1 || d[0].Title != "PG" {
			t.Fatalf("%s: drafts = %+v, err = %v", base, d, err)
		}
	}
	if key != testKey || version != AnthropicVersion {
		t.Fatalf("headers: key ok=%v, version=%q", key == testKey, version)
	}
	if got["model"] != "test-model" || got["max_tokens"] != float64(AnthropicMaxTokens) {
		t.Fatalf("request = %v", got)
	}
	if sys, _ := got["system"].(string); !strings.Contains(sys, "JSON Schema") {
		t.Fatal("system prompt does not ask for JSON")
	}
	msg := got["messages"].([]any)[0].(map[string]any)
	if msg["role"] != "user" || !strings.Contains(msg["content"].(string), "<source>\n"+source) {
		t.Fatalf("message = %v", msg)
	}
}

func TestAnthropicErrors(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var status atomic.Int32
	var body atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := int(status.Load()); s != 200 {
			w.WriteHeader(s)
		}
		_, _ = io.WriteString(w, body.Load().(string))
	}))
	defer srv.Close()
	e := newTestExtractor(t, "anthropic", srv.URL, nil)
	in := Input{SourceType: SourceFile, Text: source}
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{200, anthropicAnswer("Sure! Here are the drafts."), "decode extractor response"},
		{200, `{"content":[],"stop_reason":"end_turn"}`, "empty answer"},
		{200, `{"content":[{"type":"text","text":"{"}],"stop_reason":"max_tokens"}`, "truncated"},
		{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "server error (HTTP 529): Overloaded"},
		{429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow"}}`, "rate limited"},
	}
	for _, c := range cases {
		status.Store(int32(c.status))
		body.Store(c.body)
		if _, err := e.Extract(context.Background(), in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("HTTP %d: err = %v, want %q", c.status, err, c.want)
		}
	}

	// Anthropic always needs a key, even on loopback.
	t.Setenv(testKeyEnv, "")
	e = newTestExtractor(t, "anthropic", srv.URL, nil)
	if _, err := e.Extract(context.Background(), in); err == nil || !strings.Contains(err.Error(), "API key missing") {
		t.Fatalf("missing key: %v", err)
	}
}

func TestNewAPIConfigErrors(t *testing.T) {
	for _, typ := range []string{"openai", "anthropic"} {
		_, err := New(config.ExtractorConfig{Type: typ})
		if err == nil || !strings.Contains(err.Error(), "model is required") {
			t.Errorf("%s without model: %v", typ, err)
		}
		_, err = New(config.ExtractorConfig{Type: typ, Model: "m", BaseURL: "ftp://x"})
		if err == nil || !strings.Contains(err.Error(), "base_url") {
			t.Errorf("%s with bad base_url: %v", typ, err)
		}
	}
	e, err := New(config.ExtractorConfig{Type: "openai", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if o := e.(*OpenAI); o.BaseURL != config.DefaultOpenAIBaseURL || o.KeyEnv != config.DefaultOpenAIKeyEnv {
		t.Fatalf("openai defaults: %s %s", o.BaseURL, o.KeyEnv)
	}
	e, err = New(config.ExtractorConfig{Type: "anthropic", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if a := e.(*Anthropic); a.BaseURL != config.DefaultAnthropicBaseURL || a.KeyEnv != config.DefaultAnthropicKeyEnv {
		t.Fatalf("anthropic defaults: %s %s", a.BaseURL, a.KeyEnv)
	}
}

func TestAPITruncatesInput(t *testing.T) {
	t.Setenv(testKeyEnv, testKey)
	var userLen atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userLen.Store(int64(len([]rune(req.Messages[1].Content))))
		_, _ = io.WriteString(w, openAIAnswer(`{"drafts":[]}`))
	}))
	defer srv.Close()
	e := newTestExtractor(t, "openai", srv.URL, nil)
	if _, err := e.Extract(context.Background(), Input{SourceType: SourceFile, Text: strings.Repeat("я", MaxInputRunes+500)}); err != nil {
		t.Fatal(err)
	}
	if want := int64(MaxInputRunes + len([]rune(sourceBlock(Input{})))); userLen.Load() != want {
		t.Fatalf("user message runes = %d, want %d", userLen.Load(), want)
	}
	if d, err := e.Extract(context.Background(), Input{Text: " \n"}); d != nil || err != nil {
		t.Fatal("empty input must not call the API")
	}
}
