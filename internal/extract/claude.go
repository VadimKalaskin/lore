package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
)

// EnvIngest is set for every `claude -p` started here; lore hooks exit
// immediately under it, which prevents hook recursion. It mirrors
// hooks.EnvIngest without importing the hooks package.
const EnvIngest = "LORE_INGEST"

// DefaultTimeout bounds one extraction run (`claude -p` or an API call).
const DefaultTimeout = 15 * time.Minute

// MaxInputRunes caps the source text sent to the model.
const MaxInputRunes = 120_000

// Runner executes a command with stdin and returns stdout. It is swapped
// in tests.
type Runner func(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error)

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
		return newOpenAI(cfg)
	case config.ExtractorAnthropic:
		return newAnthropic(cfg)
	case config.ExtractorNoop:
		return Noop{}, nil
	}
	return nil, fmt.Errorf("unknown extractor type %q (want claude_cli, openai, anthropic or noop)", cfg.Type)
}

// Name implements Extractor.
func (c *ClaudeCLI) Name() string { return "claude_cli" }

// Args returns the command-line arguments of one run: print mode, JSON
// output validated by the schema, no tools, no MCP servers, no user or
// project settings (hooks, CLAUDE.md), no saved session, so the run cannot
// touch anything and leaves no transcript.
func (c *ClaudeCLI) Args() []string {
	args := []string{"-p", "--output-format", "json", "--json-schema", Schema(),
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence"}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	return args
}

// Extract implements Extractor.
func (c *ClaudeCLI) Extract(ctx context.Context, in Input) ([]Draft, error) {
	in, ok := truncate(in)
	if !ok {
		return nil, nil
	}
	ctx, cancel := withTimeout(ctx, c.Timeout)
	defer cancel()

	prompt := Prompt(in) + "\n\n" + sourceBlock(in)
	env := append(os.Environ(), EnvIngest+"=1")
	run := c.Run
	if run == nil {
		run = execRunner
	}
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	out, err := run(ctx, env, []byte(prompt), bin, c.Args()...)
	if err != nil {
		return nil, fmt.Errorf("claude -p: %w", err)
	}
	raw, err := resultJSON(out)
	if err != nil {
		return nil, err
	}
	return Parse(raw, in)
}

// resultJSON extracts the structured answer from `--output-format json`
// output: structured_output when the schema was enforced, otherwise the
// result text (possibly fenced) parsed as JSON.
func resultJSON(out []byte) ([]byte, error) {
	var env struct {
		IsError          bool            `json:"is_error"`
		Subtype          string          `json:"subtype"`
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &env); err != nil {
		return nil, fmt.Errorf("decode claude output: %w", err)
	}
	if env.IsError {
		return nil, fmt.Errorf("claude returned an error (%s): %s", env.Subtype, firstN(env.Result, 300))
	}
	if len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		return env.StructuredOutput, nil
	}
	s := stripFence(env.Result)
	if s == "" {
		return nil, errors.New("claude returned no structured output")
	}
	return []byte(s), nil
}

func execRunner(ctx context.Context, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(stdin)
	// Run outside any repository so project settings and CLAUDE.md files
	// of the cwd do not leak into the extraction.
	cmd.Dir = os.TempDir()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, firstN(stderr.String(), 300))
	}
	return out, nil
}

// truncate caps in.Text at MaxInputRunes; ok is false for an empty text,
// which needs no model call.
func truncate(in Input) (Input, bool) {
	if r := []rune(in.Text); len(r) > MaxInputRunes {
		in.Text = string(r[:MaxInputRunes])
	}
	return in, strings.TrimSpace(in.Text) != ""
}

// withTimeout bounds ctx by timeout, or DefaultTimeout when it is not positive.
func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

// sourceBlock wraps the (already truncated) source text in <source> tags.
func sourceBlock(in Input) string {
	return "<source>\n" + in.Text + "\n</source>\n"
}

// stripFence trims s and removes a surrounding markdown code fence.
func stripFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func firstN(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
