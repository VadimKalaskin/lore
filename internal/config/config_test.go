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
