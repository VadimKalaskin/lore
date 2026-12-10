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

func TestValidateListenAllowAny(t *testing.T) {
	cfg := Default()
	cfg.ListenAllowAny = true
	for _, addr := range []string{"0.0.0.0:7777", "[::]:7777", ":7777", "127.0.0.1:7777"} {
		cfg.Listen = addr
		if err := cfg.Validate(); err != nil {
			t.Errorf("listen %q with opt-in: %v", addr, err)
		}
	}
	// The opt-in covers the unspecified address only, never a specific
	// non-loopback IP.
	for _, addr := range []string{"192.168.1.5:7777", "10.0.0.1:7777", "example.com:7777"} {
		cfg.Listen = addr
		if err := cfg.Validate(); err == nil {
			t.Errorf("listen %q must be rejected even with the opt-in", addr)
		}
	}
}

func TestLoadListenAllowAnyEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "0.0.0.0:7777")

	t.Setenv(EnvListenAllowAny, "")
	if _, err := Load(path); err == nil {
		t.Fatal("0.0.0.0 without the opt-in must be rejected")
	}
	t.Setenv(EnvListenAllowAny, "0")
	if _, err := Load(path); err == nil {
		t.Fatal("0.0.0.0 with the opt-in disabled must be rejected")
	}
	t.Setenv(EnvListenAllowAny, "yes please")
	if _, err := Load(path); err == nil {
		t.Fatal("a non-boolean opt-in must be an error")
	}
	t.Setenv(EnvListenAllowAny, "1")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load with opt-in: %v", err)
	}
	if !cfg.ListenAllowAny || cfg.Listen != "0.0.0.0:7777" {
		t.Fatalf("unexpected cfg: listen=%q allow=%v", cfg.Listen, cfg.ListenAllowAny)
	}
}

func TestLoadIgnoresListenAllowAnyInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "listen: 0.0.0.0:7777\nlisten_allow_any: true\nListenAllowAny: true\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	t.Setenv(EnvListenAllowAny, "")
	if _, err := Load(path); err == nil {
		t.Fatal("the opt-in must come from the environment only")
	}
}

func TestLoadLogDirAndOllamaEnv(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	t.Setenv(EnvLogDir, "-")
	t.Setenv(EnvOllamaURL, "http://ollama:11434")
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LogDir != "-" {
		t.Fatalf("log dir = %q", cfg.LogDir)
	}
	if cfg.Ollama.URL != "http://ollama:11434" || cfg.Ollama.Model != "bge-m3" {
		t.Fatalf("ollama = %+v", cfg.Ollama)
	}
}

func TestDefaultLogDir(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	if got := DefaultLogDir("darwin", getenv); got != "~/Library/Logs/lore" {
		t.Fatalf("darwin: %s", got)
	}
	if got := DefaultLogDir("linux", getenv); got != "~/.local/state/lore/logs" {
		t.Fatalf("linux: %s", got)
	}
	env["XDG_STATE_HOME"] = "state"
	if got := DefaultLogDir("linux", getenv); got != "~/.local/state/lore/logs" {
		t.Fatalf("linux, relative XDG_STATE_HOME: %s", got)
	}
	env["XDG_STATE_HOME"] = "/var/state/u"
	if got := DefaultLogDir("linux", getenv); got != "/var/state/u/lore/logs" {
		t.Fatalf("linux, XDG_STATE_HOME: %s", got)
	}
	if got := DefaultLogDir("darwin", getenv); got != "~/Library/Logs/lore" {
		t.Fatalf("darwin must ignore XDG_STATE_HOME: %s", got)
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
