package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// EnvIngest is set for every `claude -p` started here; lore hooks exit
// immediately under it, which prevents hook recursion. It mirrors
// hooks.EnvIngest without importing the hooks package.
const EnvIngest = "LORE_INGEST"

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

// Name implements Client.
func (c *ClaudeCLI) Name() string { return "claude_cli" }

// Args returns the command-line arguments of one run: print mode, JSON
// output validated by the schema, no tools, no MCP servers, no user or
// project settings (hooks, CLAUDE.md), no saved session, so the run cannot
// touch anything and leaves no transcript.
func (c *ClaudeCLI) Args(schema string) []string {
	args := []string{"-p", "--output-format", "json", "--json-schema", schema,
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence"}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	return args
}

// Complete implements Client: the instructions and the input go to stdin.
func (c *ClaudeCLI) Complete(ctx context.Context, req Request) ([]byte, error) {
	ctx, cancel := withTimeout(ctx, c.Timeout)
	defer cancel()
	prompt := req.Instructions + "\n\n" + req.Input
	env := append(os.Environ(), EnvIngest+"=1")
	run := c.Run
	if run == nil {
		run = execRunner
	}
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	out, err := run(ctx, env, []byte(prompt), bin, c.Args(req.Schema)...)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("claude -p: timed out after %s (raise the timeout in the config): %w",
				cmp.Or(c.Timeout, DefaultTimeout), err)
		}
		// Claude Code reports most failures on stdout as a JSON result.
		if _, jerr := ResultJSON(out); jerr != nil && len(bytes.TrimSpace(out)) > 0 {
			return nil, fmt.Errorf("claude -p: %w; %s", err, FirstN(jerr.Error(), 300))
		}
		return nil, fmt.Errorf("claude -p: %w", err)
	}
	return ResultJSON(out)
}

// ResultJSON extracts the structured answer from `--output-format json`
// output: structured_output when the schema was enforced, otherwise the
// result text (possibly fenced) parsed as JSON.
func ResultJSON(out []byte) ([]byte, error) {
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
		return nil, fmt.Errorf("claude returned an error (%s): %s", env.Subtype, FirstN(env.Result, 300))
	}
	if len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		return env.StructuredOutput, nil
	}
	s := StripFence(env.Result)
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
	// of the cwd do not leak into the call.
	cmd.Dir = os.TempDir()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, FirstN(stderr.String(), 300))
	}
	return out, nil
}
