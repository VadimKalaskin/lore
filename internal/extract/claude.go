package extract

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/llm"
)

// EnvIngest is set for every `claude -p` started here; lore hooks exit
// immediately under it, which prevents hook recursion.
const EnvIngest = llm.EnvIngest

// DefaultTimeout bounds one extraction run (`claude -p` or an API call).
const DefaultTimeout = llm.DefaultTimeout

// MaxInputRunes caps the source text sent to the model.
const MaxInputRunes = 120_000

// Runner executes a command with stdin and returns stdout. It is swapped
// in tests.
type Runner = llm.Runner

// ClaudeCLI runs headless Claude Code with a JSON schema for the answer.
type ClaudeCLI struct {
	Bin     string // default "claude"
	Model   string // "" = Claude Code default
	Timeout time.Duration
	Run     Runner
}

// New returns the extractor configured in cfg: claude_cli (default),
// openai, anthropic or noop. Static configuration errors (unknown type,
// missing model, bad base URL) are reported here; a missing API key is
// reported by Extract so that the daemon still starts without it.
func New(cfg config.ExtractorConfig) (Extractor, error) {
	switch cfg.Type {
	case "", config.ExtractorClaudeCLI:
		return &ClaudeCLI{Model: cfg.Model, Timeout: cfg.Timeout}, nil
	case config.ExtractorOpenAI:
		c, err := llm.NewOpenAI(cfg.LLM())
		if err != nil {
			return nil, err
		}
		return &OpenAI{c}, nil
	case config.ExtractorAnthropic:
		c, err := llm.NewAnthropic(cfg.LLM())
		if err != nil {
			return nil, err
		}
		return &Anthropic{c}, nil
	case config.ExtractorNoop:
		return Noop{}, nil
	}
	return nil, fmt.Errorf("unknown extractor type %q (want claude_cli, openai, anthropic or noop)", cfg.Type)
}

// Name implements Extractor.
func (c *ClaudeCLI) Name() string { return "claude_cli" }

func (c *ClaudeCLI) client() *llm.ClaudeCLI {
	return &llm.ClaudeCLI{Bin: c.Bin, Model: c.Model, Timeout: c.Timeout, Run: c.Run}
}

// Args returns the command-line arguments of one run (see llm.ClaudeCLI.Args).
func (c *ClaudeCLI) Args() []string { return c.client().Args(Schema()) }

// Extract implements Extractor.
func (c *ClaudeCLI) Extract(ctx context.Context, in Input) ([]Draft, error) {
	return complete(ctx, c.client(), in)
}

// OpenAI extracts over an OpenAI-compatible Chat Completions endpoint.
type OpenAI struct{ *llm.OpenAI }

// Extract implements Extractor.
func (o *OpenAI) Extract(ctx context.Context, in Input) ([]Draft, error) {
	return complete(ctx, o.OpenAI, in)
}

// Anthropic extracts over the Anthropic Messages API.
type Anthropic struct{ *llm.Anthropic }

// Extract implements Extractor.
func (a *Anthropic) Extract(ctx context.Context, in Input) ([]Draft, error) {
	return complete(ctx, a.Anthropic, in)
}

// complete runs one extraction through c and parses the answer.
func complete(ctx context.Context, c llm.Client, in Input) ([]Draft, error) {
	in, ok := truncate(in)
	if !ok {
		return nil, nil
	}
	raw, err := c.Complete(ctx, llm.Request{Instructions: Prompt(in), Input: sourceBlock(in), Schema: Schema()})
	if err != nil {
		return nil, err
	}
	return Parse(raw, in)
}

// truncate caps in.Text at MaxInputRunes; ok is false for an empty text,
// which needs no model call.
func truncate(in Input) (Input, bool) {
	if r := []rune(in.Text); len(r) > MaxInputRunes {
		in.Text = string(r[:MaxInputRunes])
	}
	return in, strings.TrimSpace(in.Text) != ""
}

// sourceBlock wraps the (already truncated) source text in <source> tags.
func sourceBlock(in Input) string {
	return "<source>\n" + in.Text + "\n</source>\n"
}
