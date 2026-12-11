package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
)

// AnthropicVersion is the Messages API version header value.
const AnthropicVersion = "2023-06-01"

// AnthropicMaxTokens caps the answer length of one Messages API call.
const AnthropicMaxTokens = 8192

// maxResponseBytes caps how much of an API response body is read.
const maxResponseBytes = 16 << 20

// APIBase holds what both HTTP providers share.
type APIBase struct {
	Section string // config section for messages ("extractor", "reviewer")
	BaseURL string // provider base URL without a trailing slash
	Model   string
	KeyEnv  string // name of the env var the key came from (for messages)
	APIKey  string // never logged or included in errors
	Timeout time.Duration
	Client  *http.Client // nil = http.DefaultClient; ctx bounds every call
}

// newAPIBase validates the static part of an API provider config and
// reads the key from the environment.
func newAPIBase(cfg config.LLMConfig) (APIBase, error) {
	sec := section(cfg)
	if strings.TrimSpace(cfg.Model) == "" {
		return APIBase{}, fmt.Errorf("%s %s: model is required, e.g. %s.model: %s", sec, cfg.Type, sec, exampleModel(cfg.Type))
	}
	base := cfg.ResolvedBaseURL()
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return APIBase{}, fmt.Errorf("%s %s: base_url %q: want an http(s) URL", sec, cfg.Type, base)
	}
	keyEnv := cfg.ResolvedAPIKeyEnv()
	return APIBase{Section: sec, BaseURL: strings.TrimRight(base, "/"), Model: cfg.Model, KeyEnv: keyEnv,
		APIKey: strings.TrimSpace(os.Getenv(keyEnv)), Timeout: cfg.Timeout}, nil
}

func exampleModel(typ string) string {
	if typ == config.ExtractorAnthropic {
		return "claude-sonnet-4-5"
	}
	return "gpt-4.1-mini"
}

// post sends a JSON body and returns the status code and response body.
func (b *APIBase) post(ctx context.Context, endpoint string, header http.Header, body any) (int, []byte, http.Header, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	client := b.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("read response: %w", err)
	}
	return resp.StatusCode, out, resp.Header, nil
}

// statusError turns a non-2xx answer into a short error. Rate limits and
// server errors are plain errors: callers retry them with backoff.
func (b *APIBase) statusError(provider string, status int, body []byte, h http.Header) error {
	detail := b.scrub(FirstN(apiErrorMessage(body), 300))
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%s: authentication failed (HTTP %d), check $%s: %s", provider, status, b.KeyEnv, detail)
	case status == http.StatusTooManyRequests:
		msg := fmt.Sprintf("%s: rate limited (HTTP 429)", provider)
		if ra := h.Get("Retry-After"); ra != "" {
			msg += ", retry after " + ra
		}
		return fmt.Errorf("%s: %s", msg, detail)
	case status >= 500:
		return fmt.Errorf("%s: server error (HTTP %d): %s", provider, status, detail)
	}
	return fmt.Errorf("%s: HTTP %d: %s", provider, status, detail)
}

// scrub removes the API key from s in case a server echoes it back.
func (b *APIBase) scrub(s string) string {
	if b.APIKey == "" {
		return s
	}
	return strings.ReplaceAll(s, b.APIKey, "[REDACTED]")
}

// apiErrorMessage extracts error.message from an OpenAI/Anthropic error
// body, falling back to the raw body.
func apiErrorMessage(body []byte) string {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && len(e.Error) > 0 {
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &obj) == nil && obj.Message != "" {
			return obj.Message
		}
		var s string
		if json.Unmarshal(e.Error, &s) == nil && s != "" {
			return s
		}
	}
	return string(body)
}

func (b *APIBase) callErr(provider string, err error) error {
	if b.APIKey != "" && strings.Contains(err.Error(), b.APIKey) {
		return fmt.Errorf("%s: %s", provider, b.scrub(err.Error()))
	}
	return fmt.Errorf("%s: %w", provider, err)
}

// OpenAI calls an OpenAI-compatible Chat Completions endpoint (OpenAI,
// OpenRouter, Ollama /v1, LM Studio, vLLM).
type OpenAI struct {
	APIBase
	// noJSONMode is set after the server rejected response_format, so
	// later calls skip it right away.
	noJSONMode atomic.Bool
}

// NewOpenAI validates cfg and returns the client.
func NewOpenAI(cfg config.LLMConfig) (*OpenAI, error) {
	b, err := newAPIBase(cfg)
	if err != nil {
		return nil, err
	}
	return &OpenAI{APIBase: b}, nil
}

// Name implements Client.
func (o *OpenAI) Name() string { return config.ExtractorOpenAI }

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	ResponseFormat *struct {
		Type string `json:"type"`
	} `json:"response_format,omitempty"`
}

// Complete implements Client.
func (o *OpenAI) Complete(ctx context.Context, r Request) ([]byte, error) {
	// Local servers usually need no key; hosted ones always do.
	if o.APIKey == "" && !config.IsLoopbackURL(o.BaseURL) {
		return nil, fmt.Errorf("openai: API key missing: set $%s (or %s.api_key_env)", o.KeyEnv, o.Section)
	}
	ctx, cancel := withTimeout(ctx, o.Timeout)
	defer cancel()

	req := chatRequest{Model: o.Model, Messages: []chatMessage{
		{Role: "system", Content: SystemPrompt(r)},
		{Role: "user", Content: r.Input},
	}}
	jsonMode := !o.noJSONMode.Load()
	status, body, h, err := o.send(ctx, req, jsonMode)
	if err == nil && status == http.StatusBadRequest && jsonMode {
		// Some compatible servers reject response_format: retry once
		// without it; the prompt still asks for JSON.
		status, body, h, err = o.send(ctx, req, false)
		if err == nil && status/100 == 2 {
			o.noJSONMode.Store(true)
		}
	}
	if err != nil {
		return nil, o.callErr("openai", err)
	}
	if status/100 != 2 {
		return nil, o.statusError("openai", status, body, h)
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("openai: decode response: %w", err)
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New("openai: response has no choices")
	}
	c := resp.Choices[0]
	if c.FinishReason == "length" {
		return nil, errors.New("openai: answer truncated (finish_reason=length); use a model with a larger output limit")
	}
	raw := StripFence(c.Message.Content)
	if raw == "" {
		return nil, errors.New("openai: empty answer")
	}
	return []byte(raw), nil
}

func (o *OpenAI) send(ctx context.Context, req chatRequest, jsonMode bool) (int, []byte, http.Header, error) {
	req.ResponseFormat = nil
	if jsonMode {
		req.ResponseFormat = &struct {
			Type string `json:"type"`
		}{Type: "json_object"}
	}
	h := http.Header{}
	if o.APIKey != "" {
		h.Set("Authorization", "Bearer "+o.APIKey)
	}
	return o.post(ctx, o.BaseURL+"/chat/completions", h, req)
}

// Anthropic calls the Anthropic Messages API.
type Anthropic struct {
	APIBase
}

// NewAnthropic validates cfg and returns the client.
func NewAnthropic(cfg config.LLMConfig) (*Anthropic, error) {
	b, err := newAPIBase(cfg)
	if err != nil {
		return nil, err
	}
	return &Anthropic{APIBase: b}, nil
}

// Name implements Client.
func (a *Anthropic) Name() string { return config.ExtractorAnthropic }

// Complete implements Client.
func (a *Anthropic) Complete(ctx context.Context, r Request) ([]byte, error) {
	if a.APIKey == "" {
		return nil, fmt.Errorf("anthropic: API key missing: set $%s (or %s.api_key_env)", a.KeyEnv, a.Section)
	}
	ctx, cancel := withTimeout(ctx, a.Timeout)
	defer cancel()

	req := map[string]any{
		"model":      a.Model,
		"max_tokens": AnthropicMaxTokens,
		"system":     SystemPrompt(r),
		"messages":   []chatMessage{{Role: "user", Content: r.Input}},
	}
	h := http.Header{}
	h.Set("x-api-key", a.APIKey)
	h.Set("anthropic-version", AnthropicVersion)
	endpoint := a.BaseURL + "/v1/messages"
	if strings.HasSuffix(a.BaseURL, "/v1") {
		endpoint = a.BaseURL + "/messages"
	}
	status, body, rh, err := a.post(ctx, endpoint, h, req)
	if err != nil {
		return nil, a.callErr("anthropic", err)
	}
	if status/100 != 2 {
		return nil, a.statusError("anthropic", status, body, rh)
	}
	var resp struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("anthropic: decode response: %w", err)
	}
	if resp.StopReason == "max_tokens" {
		return nil, fmt.Errorf("anthropic: answer truncated at max_tokens=%d", AnthropicMaxTokens)
	}
	var text strings.Builder
	for _, c := range resp.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	raw := StripFence(text.String())
	if raw == "" {
		return nil, errors.New("anthropic: empty answer")
	}
	return []byte(raw), nil
}
