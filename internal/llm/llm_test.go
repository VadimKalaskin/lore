package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
)

func TestClaudeCLIComplete(t *testing.T) {
	var args []string
	var stdin string
	c := &ClaudeCLI{Model: "opus", Run: func(_ context.Context, env []string, in []byte, name string, a ...string) ([]byte, error) {
		if !slices.Contains(env, EnvIngest+"=1") {
			t.Error("LORE_INGEST=1 missing")
		}
		args, stdin = append([]string{name}, a...), string(in)
		return []byte(`{"is_error":false,"structured_output":{"verdict":"reject"}}`), nil
	}}
	out, err := c.Complete(context.Background(), Request{Instructions: "judge", Input: "<draft/>", Schema: `{"type":"object"}`})
	if err != nil || string(out) != `{"verdict":"reject"}` {
		t.Fatalf("out = %s, %v", out, err)
	}
	if !slices.Contains(args, "opus") || !slices.Contains(args, `{"type":"object"}`) || stdin != "judge\n\n<draft/>" {
		t.Fatalf("args %v stdin %q", args, stdin)
	}
	c.Run = func(context.Context, []string, []byte, string, ...string) ([]byte, error) {
		return nil, errors.New("boom")
	}
	if _, err := c.Complete(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "claude -p") {
		t.Fatalf("runner error: %v", err)
	}
	// Claude Code puts its error on stdout; it must reach last_error.
	c.Run = func(context.Context, []string, []byte, string, ...string) ([]byte, error) {
		return []byte(`{"is_error":true,"subtype":"error_max_turns","result":"Credit balance is too low"}`), errors.New("exit status 1")
	}
	if _, err := c.Complete(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "Credit balance is too low") {
		t.Fatalf("stdout error lost: %v", err)
	}
	// A run killed by the timeout says so instead of "signal: killed".
	c.Timeout = time.Millisecond
	c.Run = func(ctx context.Context, _ []string, _ []byte, _ string, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, errors.New("signal: killed")
	}
	if _, err := c.Complete(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "timed out after 1ms") {
		t.Fatalf("timeout error: %v", err)
	}
}

func TestNewNamesTheSection(t *testing.T) {
	_, err := New(config.LLMConfig{Section: "reviewer", Type: "anthropic"})
	if err == nil || !strings.Contains(err.Error(), "reviewer.model") {
		t.Fatalf("err = %v", err)
	}
	if _, err := New(config.LLMConfig{Section: "reviewer", Type: "gpt"}); err == nil || !strings.Contains(err.Error(), "unknown reviewer type") {
		t.Fatalf("err = %v", err)
	}
	if c, err := New(config.LLMConfig{}); err != nil || c.Name() != "claude_cli" {
		t.Fatalf("default = %v %v", c, err)
	}
}

func TestAnthropicMissingKeyNamesSection(t *testing.T) {
	t.Setenv("LORE_TEST_LLM_KEY", "")
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c, err := New(config.LLMConfig{Section: "reviewer", Type: "anthropic", Model: "m", BaseURL: srv.URL, APIKeyEnv: "LORE_TEST_LLM_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Complete(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "reviewer.api_key_env") {
		t.Fatalf("err = %v", err)
	}
}
