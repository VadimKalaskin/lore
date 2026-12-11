package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadProviderPresets(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// A preset with a default model needs nothing else.
	cfg, err := Load(write("reviewer:\n  type: nvidia\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	r := cfg.Reviewer
	if r.Type != ExtractorOpenAI || r.Model != "nvidia/nemotron-3-ultra-550b-a55b" ||
		r.LLM().ResolvedBaseURL() != "https://integrate.api.nvidia.com/v1" || r.LLM().ResolvedAPIKeyEnv() != "NVIDIA_API_KEY" {
		t.Fatalf("nvidia reviewer = %+v", r)
	}
	if r.Mode != ReviewerSuggest {
		t.Fatalf("reviewer mode default lost: %q", r.Mode)
	}

	// Explicit model, base_url and api_key_env win over the preset.
	cfg, err = Load(write("extractor:\n  type: openrouter\n  model: nvidia/nemotron-3-ultra-550b-a55b:free\n  api_key_env: MY_OR_KEY\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	e := cfg.Extractor
	if e.Type != ExtractorOpenAI || e.Model != "nvidia/nemotron-3-ultra-550b-a55b:free" ||
		e.ResolvedBaseURL() != "https://openrouter.ai/api/v1" || e.ResolvedAPIKeyEnv() != "MY_OR_KEY" {
		t.Fatalf("openrouter extractor = %+v", e)
	}

	// Local presets point at loopback, so no key is sent.
	cfg, err = Load(write("extractor:\n  type: ollama\n  model: qwen3:14b\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !IsLoopbackURL(cfg.Extractor.LLM().ResolvedBaseURL()) {
		t.Fatalf("ollama base = %q", cfg.Extractor.LLM().ResolvedBaseURL())
	}

	// A preset without a default model asks for one, and does not inherit the Claude alias.
	_, err = Load(write("reviewer:\n  type: gemini\n"))
	if err == nil || !strings.Contains(err.Error(), "gemini needs a model") {
		t.Fatalf("gemini without model: err = %v", err)
	}
	if _, err := Load(write("extractor:\n  type: groq\n")); err == nil {
		t.Fatal("groq without model must be rejected")
	}

	for name, p := range Presets {
		if !strings.HasPrefix(p.BaseURL, "http") || p.KeyEnv == "" {
			t.Errorf("preset %s incomplete: %+v", name, p)
		}
	}
}
