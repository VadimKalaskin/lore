package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewerDefaults(t *testing.T) {
	r := Default().Reviewer
	if r.Type != ExtractorClaudeCLI || r.Model != "opus" || r.Mode != ReviewerSuggest || r.DailyLimit != 100 ||
		r.AutoThreshold != 0.9 || strings.Join(r.AutoActions, ",") != "reject,merge,rescope" {
		t.Fatalf("defaults = %+v", r)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewerValidateForbidsAutoApprove(t *testing.T) {
	r := DefaultReviewer()
	r.AutoActions = []string{"reject", "approve"}
	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), "approve is never automatic") {
		t.Fatalf("approve in auto_actions: %v", err)
	}
	for _, bad := range []func(*ReviewerConfig){
		func(c *ReviewerConfig) { c.Mode = "yolo" },
		func(c *ReviewerConfig) { c.AutoThreshold = 1.2 },
		func(c *ReviewerConfig) { c.AutoActions = []string{"archive"} },
		func(c *ReviewerConfig) { c.Type = "gpt" },
		func(c *ReviewerConfig) { c.Type, c.Model = ExtractorOpenAI, "" },
		func(c *ReviewerConfig) { c.BaseURL = "ftp://x" },
	} {
		c := DefaultReviewer()
		bad(&c)
		if c.Validate() == nil {
			t.Errorf("config %+v must be rejected", c)
		}
	}
}

func TestLoadReviewerSection(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	t.Setenv(EnvListen, "")
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := "reviewer:\n  mode: auto\n  auto_threshold: 0.95\n  auto_actions: [reject]\n  timeout: 3m\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Reviewer
	if r.Mode != ReviewerAuto || r.AutoThreshold != 0.95 || len(r.AutoActions) != 1 || r.Timeout != 3*time.Minute ||
		r.Model != "opus" || r.Type != ExtractorClaudeCLI || r.DailyLimit != 100 {
		t.Fatalf("reviewer = %+v", r)
	}
	if !r.AutoAllowed("reject") || r.AutoAllowed("merge") {
		t.Fatal("AutoAllowed")
	}

	// An API reviewer must name its model instead of inheriting "opus".
	if err := os.WriteFile(path, []byte("reviewer:\n  type: anthropic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "reviewer.model is required") {
		t.Fatalf("anthropic without model: %v", err)
	}
	if err := os.WriteFile(path, []byte("reviewer:\n  auto_actions: [approve]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("approve in auto_actions must fail to load")
	}
	if err := os.WriteFile(path, []byte("reviewer:\n  type: noop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(path); err != nil || cfg.Reviewer.Enabled() {
		t.Fatalf("noop reviewer: %+v %v", cfg.Reviewer, err)
	}
}
