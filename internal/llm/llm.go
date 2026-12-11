// Package llm is the small model-call layer shared by the extractor and the
// inbox reviewer: one structured (JSON) completion over headless Claude Code
// (`claude -p`), an OpenAI-compatible Chat Completions endpoint or the
// Anthropic Messages API. Callers own their prompts, schemas and parsing.
package llm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
)

// Request is one structured completion.
type Request struct {
	// Instructions are the task instructions (the system prompt of API
	// providers; the head of the stdin prompt for claude_cli).
	Instructions string
	// Input is the material to work on (the user message).
	Input string
	// Schema is the JSON Schema of the answer.
	Schema string
}

// Client runs structured completions and returns the raw JSON answer.
type Client interface {
	// Name is the provider type (claude_cli, openai, anthropic).
	Name() string
	Complete(ctx context.Context, req Request) ([]byte, error)
}

// DefaultTimeout bounds one call when the config sets none.
const DefaultTimeout = 15 * time.Minute

// New returns the client for cfg: claude_cli (default), openai or
// anthropic. Static configuration errors (unknown type, missing model, bad
// base URL) are reported here; a missing API key is reported by Complete so
// that the daemon still starts without it. noop has no client: callers
// check for it first.
func New(cfg config.LLMConfig) (Client, error) {
	switch cfg.Type {
	case "", config.ExtractorClaudeCLI:
		return &ClaudeCLI{Model: cfg.Model, Timeout: cfg.Timeout}, nil
	case config.ExtractorOpenAI:
		return NewOpenAI(cfg)
	case config.ExtractorAnthropic:
		return NewAnthropic(cfg)
	}
	return nil, fmt.Errorf("unknown %s type %q (want claude_cli, openai, anthropic or noop)", section(cfg), cfg.Type)
}

// SystemPrompt is the instructions plus an explicit JSON-output instruction
// with the schema, for API providers that cannot enforce the schema.
func SystemPrompt(req Request) string {
	return req.Instructions + "\n\nRespond with a single JSON object only: no prose, no markdown code fences. " +
		"It must validate against this JSON Schema:\n" + req.Schema
}

func section(cfg config.LLMConfig) string {
	if cfg.Section == "" {
		return "llm"
	}
	return cfg.Section
}

// withTimeout bounds ctx by timeout, or DefaultTimeout when it is not positive.
func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

// StripFence trims s and removes what models put around the JSON answer:
// a reasoning block (<think>…</think>, emitted by reasoning models such as
// Nemotron, DeepSeek-R1 or Qwen3 on OpenAI-compatible servers), a markdown
// code fence, and prose before the first or after the last brace.
func StripFence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "</think>"); i >= 0 {
		s = strings.TrimSpace(s[i+len("</think>"):])
	}
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
			s = s[i : j+1]
		}
	}
	return s
}

// FirstN clips s to n runes with an ellipsis.
func FirstN(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
