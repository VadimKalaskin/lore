package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Loaded {
		t.Fatal("Loaded must be false for a missing file")
	}
	if cfg.Listen != "127.0.0.1:7777" {
		t.Fatalf("listen = %q", cfg.Listen)
	}
	if len(cfg.Roots) != 1 || cfg.Roots[0][0] == '~' {
		t.Fatalf("roots not expanded: %v", cfg.Roots)
	}
}

func TestLoadFileOverridesAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := `
listen: 127.0.0.1:9999
roots: [/tmp/a]
extractor:
  timeout: 20m
projects:
  x:
    components: [src/y]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDatabaseURL, "postgres://u:p@localhost:1/db")
	t.Setenv(EnvListen, "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Loaded || cfg.Listen != "127.0.0.1:9999" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.DatabaseURL != "postgres://u:p@localhost:1/db" {
		t.Fatalf("env override ignored: %q", cfg.DatabaseURL)
	}
	if _, ok := cfg.Projects["acme-api"]; ok {
		t.Fatal("projects map from file must replace defaults")
	}
	if got := cfg.Projects["x"].Components; len(got) != 1 || got[0] != "src/y" {
		t.Fatalf("components = %v", got)
	}
	if cfg.Extractor.Timeout != 20*time.Minute {
		t.Fatalf("extractor timeout = %v", cfg.Extractor.Timeout)
	}
	// Untouched keys of a section keep defaults.
	if cfg.Extractor.Model != "sonnet" || cfg.Extractor.DailyLimit != 30 {
		t.Fatalf("extractor defaults lost: %+v", cfg.Extractor)
	}
	// Untouched sections keep defaults.
	if cfg.Ollama.Model != "bge-m3" {
		t.Fatalf("ollama model = %q", cfg.Ollama.Model)
	}
}

func TestValidateRejectsNonLoopback(t *testing.T) {
	cfg := Default()
	for _, addr := range []string{"0.0.0.0:7777", "192.168.1.5:7777", ":7777"} {
		cfg.Listen = addr
		if err := cfg.Validate(); err == nil {
			t.Errorf("listen %q must be rejected", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:7777", "localhost:7777", "[::1]:7777"} {
		cfg.Listen = addr
		if err := cfg.Validate(); err != nil {
			t.Errorf("listen %q: %v", addr, err)
		}
	}
}

func TestLoadAPIExtractor(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	cfg, err := Load(write("extractor:\n  type: openai\n  model: gpt-4.1-mini\n  base_url: http://127.0.0.1:11434/v1\n  api_key_env: MY_KEY\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e := cfg.Extractor
	if e.Type != ExtractorOpenAI || e.Model != "gpt-4.1-mini" || e.BaseURL != "http://127.0.0.1:11434/v1" || e.APIKeyEnv != "MY_KEY" {
		t.Fatalf("extractor = %+v", e)
	}
	if e.ResolvedAPIKeyEnv() != "MY_KEY" || !IsLoopbackURL(e.ResolvedBaseURL()) {
		t.Fatalf("resolved = %q %q", e.ResolvedAPIKeyEnv(), e.ResolvedBaseURL())
	}
	if e.DailyLimit != 30 || e.Timeout != 15*time.Minute {
		t.Fatalf("extractor defaults lost: %+v", e)
	}

	// An API provider does not inherit the Claude Code model alias.
	cfg, err = Load(write("extractor:\n  type: anthropic\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e = cfg.Extractor
	if e.Model != "" || e.ResolvedBaseURL() != DefaultAnthropicBaseURL || e.ResolvedAPIKeyEnv() != DefaultAnthropicKeyEnv {
		t.Fatalf("anthropic defaults = %+v", e)
	}

	if _, err := Load(write("extractor:\n  type: openai\n  model: m\n  base_url: \"not a url\"\n")); err == nil {
		t.Fatal("invalid base_url must be rejected")
	}
}

func TestExtractorDefaultsUnchanged(t *testing.T) {
	e := Default().Extractor
	if e.Type != ExtractorClaudeCLI || e.Model != "sonnet" || e.BaseURL != "" || e.APIKeyEnv != "" || e.IsAPI() {
		t.Fatalf("default extractor = %+v", e)
	}
	if (ExtractorConfig{Type: ExtractorOpenAI}).ResolvedBaseURL() != DefaultOpenAIBaseURL ||
		(ExtractorConfig{Type: ExtractorOpenAI}).ResolvedAPIKeyEnv() != DefaultOpenAIKeyEnv {
		t.Fatal("openai defaults")
	}
	for raw, want := range map[string]bool{
		"http://localhost:1234/v1": true, "http://127.0.0.1:11434/v1": true, "http://[::1]:8000/v1": true,
		"https://api.openai.com/v1": false, "http://192.168.1.2:11434/v1": false, "::bad": false,
	} {
		if IsLoopbackURL(raw) != want {
			t.Errorf("IsLoopbackURL(%q) != %v", raw, want)
		}
	}
}
