// Package config loads ~/.config/lore/config.yaml and applies defaults.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Env variables that override the config file. They exist mostly for tests
// and one-off runs; the config file stays the primary source.
const (
	EnvConfigPath  = "LORE_CONFIG"
	EnvDatabaseURL = "LORE_DATABASE_URL"
	EnvListen      = "LORE_LISTEN"
	EnvLogDir      = "LORE_LOG_DIR"
	EnvOllamaURL   = "LORE_OLLAMA_URL"
	// EnvListenAllowAny opts in to listening on the unspecified address
	// (0.0.0.0 / ::). It exists for containers only, where the port is
	// published on the host's loopback; see docs/adr/0007-container-listen.md.
	EnvListenAllowAny = "LORE_LISTEN_ALLOW_ANY"
)

// Config.
type Config struct {
	Listen          string                     `yaml:"listen"`
	DatabaseURL     string                     `yaml:"database_url"`
	Roots           []string                   `yaml:"roots"`
	Exclude         []string                   `yaml:"exclude"`
	Projects        map[string]ProjectOverride `yaml:"projects"`
	TicketPatterns  []string                   `yaml:"ticket_patterns"`
	Ollama          OllamaConfig               `yaml:"ollama"`
	Extractor       ExtractorConfig            `yaml:"extractor"`
	Reviewer        ReviewerConfig             `yaml:"reviewer"`
	SecretsDenylist []string                   `yaml:"secrets_denylist"`
	// LogDir receives lore.log and hooks.log; "-" logs to stderr instead
	// (useful in containers).
	LogDir string       `yaml:"log_dir"`
	Backup BackupConfig `yaml:"backup"`

	// Path is the file the config was read from; Loaded is false when the
	// file does not exist and pure defaults are in effect.
	Path   string `yaml:"-"`
	Loaded bool   `yaml:"-"`

	// ListenAllowAny permits an unspecified listen address (0.0.0.0, ::).
	// It is set only by $LORE_LISTEN_ALLOW_ANY, never by the config file, so
	// a stray config line cannot expose the daemon on the network.
	ListenAllowAny bool `yaml:"-"`
}

// ProjectOverride is a manual refinement on top of `lore projects scan`.
type ProjectOverride struct {
	Components []string `yaml:"components"`
}

// OllamaConfig points at the local embedding server.
type OllamaConfig struct {
	URL   string `yaml:"url"`
	Model string `yaml:"model"`
}

// Extractor types.
const (
	ExtractorClaudeCLI = "claude_cli"
	ExtractorOpenAI    = "openai"
	ExtractorAnthropic = "anthropic"
	ExtractorNoop      = "noop"
)

// Provider defaults of the API-based extractors.
const (
	DefaultOpenAIBaseURL    = "https://api.openai.com/v1"
	DefaultAnthropicBaseURL = "https://api.anthropic.com"
	DefaultOpenAIKeyEnv     = "OPENAI_API_KEY"
	DefaultAnthropicKeyEnv  = "ANTHROPIC_API_KEY"
)

// Preset is a well-known OpenAI-compatible provider. Using its name as the
// extractor or reviewer type is shorthand for type openai with this base
// URL and key variable (docs/providers.md).
type Preset struct {
	BaseURL string
	KeyEnv  string // empty: no key (local servers)
	// Model is used when the config names none; empty means the model is required.
	Model string
}

// Presets are the provider shorthands accepted as extractor.type and reviewer.type.
var Presets = map[string]Preset{
	"nvidia":     {BaseURL: "https://integrate.api.nvidia.com/v1", KeyEnv: "NVIDIA_API_KEY", Model: "nvidia/nemotron-3-ultra-550b-a55b"},
	"openrouter": {BaseURL: "https://openrouter.ai/api/v1", KeyEnv: "OPENROUTER_API_KEY"},
	"gemini":     {BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", KeyEnv: "GEMINI_API_KEY"},
	"groq":       {BaseURL: "https://api.groq.com/openai/v1", KeyEnv: "GROQ_API_KEY"},
	"deepseek":   {BaseURL: "https://api.deepseek.com/v1", KeyEnv: "DEEPSEEK_API_KEY", Model: "deepseek-chat"},
	"mistral":    {BaseURL: "https://api.mistral.ai/v1", KeyEnv: "MISTRAL_API_KEY"},
	"ollama":     {BaseURL: "http://127.0.0.1:11434/v1", KeyEnv: "LORE_OLLAMA_API_KEY"},
	"lmstudio":   {BaseURL: "http://127.0.0.1:1234/v1", KeyEnv: "LORE_LMSTUDIO_API_KEY"},
}

// applyPreset rewrites a preset type to openai and fills the base URL, key
// variable and, when the file names no model, the preset's default model.
// Explicit base_url and api_key_env win over the preset.
func applyPreset(typ, model, baseURL, keyEnv *string, modelInFile bool) error {
	p, ok := Presets[*typ]
	if !ok {
		return nil
	}
	name := *typ
	*typ = ExtractorOpenAI
	if *baseURL == "" {
		*baseURL = p.BaseURL
	}
	if *keyEnv == "" {
		*keyEnv = p.KeyEnv
	}
	if !modelInFile || strings.TrimSpace(*model) == "" {
		*model = p.Model
	}
	if strings.TrimSpace(*model) == "" {
		return fmt.Errorf("type %s needs a model, e.g. model: %s", name, presetExample(name))
	}
	return nil
}

func presetExample(name string) string {
	switch name {
	case "openrouter":
		return "nvidia/nemotron-3-ultra-550b-a55b:free"
	case "gemini":
		return "gemini-3.8-flash"
	case "groq":
		return "openai/gpt-oss-120b"
	case "mistral":
		return "mistral-large-latest"
	case "ollama":
		return "qwen3:14b"
	}
	return "<model id>"
}

// ExtractorConfig configures the LLM extractor (phase P4).
type ExtractorConfig struct {
	// Type is claude_cli (default), openai (any OpenAI-compatible Chat
	// Completions endpoint), anthropic (Messages API) or noop.
	Type            string `yaml:"type"`
	MinSessionTurns int    `yaml:"min_session_turns"`
	DailyLimit      int    `yaml:"daily_limit"`
	// Model is passed to `claude -p --model` (empty uses the Claude Code
	// default); for openai and anthropic it is required.
	Model string `yaml:"model"`
	// Timeout bounds one extraction run, e.g. "15m". Long sessions need
	// several minutes; zero or negative falls back to the extractor default.
	Timeout time.Duration `yaml:"timeout"`
	// BaseURL of the API for openai/anthropic; empty uses the provider
	// default (DefaultOpenAIBaseURL, DefaultAnthropicBaseURL).
	BaseURL string `yaml:"base_url"`
	// APIKeyEnv names the environment variable holding the API key; empty
	// uses OPENAI_API_KEY or ANTHROPIC_API_KEY. The key itself is never
	// stored in the config file.
	APIKeyEnv string `yaml:"api_key_env"`
}

// LLM returns the provider part of the extractor config.
func (e ExtractorConfig) LLM() LLMConfig {
	return LLMConfig{Section: "extractor", Type: e.Type, Model: e.Model, Timeout: e.Timeout, BaseURL: e.BaseURL, APIKeyEnv: e.APIKeyEnv}
}

// IsAPI reports whether the extractor calls an HTTP API (openai, anthropic).
func (e ExtractorConfig) IsAPI() bool { return e.LLM().IsAPI() }

// ResolvedBaseURL returns BaseURL or the provider default ("" for non-API types).
func (e ExtractorConfig) ResolvedBaseURL() string { return e.LLM().ResolvedBaseURL() }

// ResolvedAPIKeyEnv returns APIKeyEnv or the provider default ("" for non-API types).
func (e ExtractorConfig) ResolvedAPIKeyEnv() string { return e.LLM().ResolvedAPIKeyEnv() }

// LLMConfig is the model provider shared by the extractor and the reviewer:
// claude_cli, openai, anthropic or noop (see internal/llm).
type LLMConfig struct {
	// Section names the config section ("extractor", "reviewer") in
	// error messages.
	Section   string
	Type      string
	Model     string
	Timeout   time.Duration
	BaseURL   string
	APIKeyEnv string
}

// IsAPI reports whether the provider is an HTTP API (openai, anthropic).
func (l LLMConfig) IsAPI() bool {
	return l.Type == ExtractorOpenAI || l.Type == ExtractorAnthropic
}

// ResolvedBaseURL returns BaseURL or the provider default ("" for non-API types).
func (l LLMConfig) ResolvedBaseURL() string {
	if l.BaseURL != "" {
		return l.BaseURL
	}
	switch l.Type {
	case ExtractorOpenAI:
		return DefaultOpenAIBaseURL
	case ExtractorAnthropic:
		return DefaultAnthropicBaseURL
	}
	return ""
}

// ResolvedAPIKeyEnv returns APIKeyEnv or the provider default ("" for non-API types).
func (l LLMConfig) ResolvedAPIKeyEnv() string {
	if l.APIKeyEnv != "" {
		return l.APIKeyEnv
	}
	switch l.Type {
	case ExtractorOpenAI:
		return DefaultOpenAIKeyEnv
	case ExtractorAnthropic:
		return DefaultAnthropicKeyEnv
	}
	return ""
}

// Reviewer modes.
const (
	// ReviewerSuggest stores suggestions only; a human applies them.
	ReviewerSuggest = "suggest"
	// ReviewerAuto also applies confident reject/merge/rescope suggestions.
	ReviewerAuto = "auto"
)

// Reviewer verdicts that auto mode may apply. Approve is deliberately
// absent: an LLM never makes knowledge active (docs/adr/0009-llm-reviewer.md).
const (
	AutoReject  = "reject"
	AutoMerge   = "merge"
	AutoRescope = "rescope"
)

// ReviewerConfig configures the LLM inbox reviewer, which suggests a
// verdict for every draft in the review queue (docs/reviewer.md).
type ReviewerConfig struct {
	// Type is claude_cli (default), openai, anthropic or noop (disabled).
	Type string `yaml:"type"`
	// Model is passed to `claude -p --model` (default "opus"); required
	// for openai and anthropic.
	Model     string        `yaml:"model"`
	BaseURL   string        `yaml:"base_url"`
	APIKeyEnv string        `yaml:"api_key_env"`
	Timeout   time.Duration `yaml:"timeout"`
	// DailyLimit caps model calls per local day (<= 0 = unlimited).
	DailyLimit int `yaml:"daily_limit"`
	// Mode is suggest (default) or auto.
	Mode string `yaml:"mode"`
	// AutoThreshold is the minimum confidence auto mode acts on.
	AutoThreshold float64 `yaml:"auto_threshold"`
	// AutoActions lists the verdicts auto mode may apply: reject, merge,
	// rescope. approve is rejected by Validate.
	AutoActions []string `yaml:"auto_actions"`
}

// LLM returns the provider part of the reviewer config.
func (r ReviewerConfig) LLM() LLMConfig {
	return LLMConfig{Section: "reviewer", Type: r.Type, Model: r.Model, Timeout: r.Timeout, BaseURL: r.BaseURL, APIKeyEnv: r.APIKeyEnv}
}

// Enabled reports whether the reviewer runs at all.
func (r ReviewerConfig) Enabled() bool { return r.Type != ExtractorNoop }

// AutoAllowed reports whether auto mode may apply verdict.
func (r ReviewerConfig) AutoAllowed(verdict string) bool {
	for _, a := range r.AutoActions {
		if a == verdict {
			return true
		}
	}
	return false
}

// Validate checks the reviewer section.
func (r ReviewerConfig) Validate() error {
	switch r.Type {
	case "", ExtractorClaudeCLI, ExtractorOpenAI, ExtractorAnthropic, ExtractorNoop:
	default:
		return fmt.Errorf("config reviewer.type %q: want claude_cli, openai, anthropic or noop", r.Type)
	}
	if r.LLM().IsAPI() && strings.TrimSpace(r.Model) == "" {
		return fmt.Errorf("config reviewer.model is required for reviewer.type %s", r.Type)
	}
	switch r.Mode {
	case ReviewerSuggest, ReviewerAuto:
	default:
		return fmt.Errorf("config reviewer.mode %q: want suggest or auto", r.Mode)
	}
	if r.AutoThreshold < 0 || r.AutoThreshold > 1 {
		return fmt.Errorf("config reviewer.auto_threshold %v: want a number in 0..1", r.AutoThreshold)
	}
	for _, a := range r.AutoActions {
		switch a {
		case AutoReject, AutoMerge, AutoRescope:
		case "approve":
			return errors.New("config reviewer.auto_actions: approve is never automatic; a human approves every draft (allowed: reject, merge, rescope)")
		default:
			return fmt.Errorf("config reviewer.auto_actions: unknown action %q (allowed: reject, merge, rescope)", a)
		}
	}
	if r.BaseURL != "" {
		u, err := url.Parse(r.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("config reviewer.base_url %q: want an http(s) URL", r.BaseURL)
		}
	}
	return nil
}

// DefaultReviewer is the reviewer section used when the file has none.
func DefaultReviewer() ReviewerConfig {
	return ReviewerConfig{
		Type: ExtractorClaudeCLI, Model: "opus", Timeout: 5 * time.Minute, DailyLimit: 100,
		Mode: ReviewerSuggest, AutoThreshold: 0.9, AutoActions: []string{AutoReject, AutoMerge, AutoRescope},
	}
}

// IsLoopbackURL reports whether raw is an http(s) URL pointing at
// localhost or a loopback IP (a local Ollama, LM Studio or vLLM).
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BackupConfig configures `lore backup` and `lore restore`.
type BackupConfig struct {
	// Dir receives lore-YYYYMMDD.dump files.
	Dir string `yaml:"dir"`
	// Container is the Docker container whose pg_dump/pg_restore are used;
	// it must publish the port of database_url.
	Container string `yaml:"container"`
	// Keep is the number of daily dumps retained by rotation.
	Keep int `yaml:"keep"`
}

// Default returns the configuration used when no file exists.
func Default() Config {
	return Config{
		Listen:          "127.0.0.1:7777",
		DatabaseURL:     "postgres://lore:lore@127.0.0.1:5433/lore?sslmode=disable",
		Roots:           []string{"~/code"},
		Exclude:         []string{"**/node_modules/**", "**/vendor/**", "**/.dart_tool/**"},
		TicketPatterns:  []string{`\b[A-Z][A-Z0-9]+-\d+\b`},
		Ollama:          OllamaConfig{URL: "http://127.0.0.1:11434", Model: "bge-m3"},
		Extractor:       ExtractorConfig{Type: "claude_cli", MinSessionTurns: 6, DailyLimit: 30, Model: "sonnet", Timeout: 15 * time.Minute},
		Reviewer:        DefaultReviewer(),
		SecretsDenylist: []string{".env*", "*sa.json", "*.pem", "*.key", "id_rsa*"},
		LogDir:          DefaultLogDir(runtime.GOOS, os.Getenv),
		Backup:          BackupConfig{Dir: "~/lore-backups", Container: "lore-postgres", Keep: 14},
	}
}

// DefaultLogDir returns the default log_dir for goos: ~/Library/Logs/lore on
// macOS, ${XDG_STATE_HOME:-~/.local/state}/lore/logs on Linux. A relative
// XDG_STATE_HOME is ignored, as the XDG spec requires.
func DefaultLogDir(goos string, getenv func(string) string) string {
	if goos != "linux" {
		return "~/Library/Logs/lore"
	}
	if x := getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "lore", "logs")
	}
	return "~/.local/state/lore/logs"
}

// DefaultPath is ~/.config/lore/config.yaml.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".config", "lore", "config.yaml"), nil
}

// Load reads the config from path (or $LORE_CONFIG, or the default path).
// A missing file is not an error: defaults are returned with Loaded=false.
func Load(path string) (Config, error) {
	if path == "" {
		path = os.Getenv(EnvConfigPath)
	}
	if path == "" {
		p, err := DefaultPath()
		if err != nil {
			return Config{}, err
		}
		path = p
	}

	cfg := Default()
	cfg.Path = path

	// API keys for the extractor and reviewer may live in <config dir>/env,
	// which services started by launchd or systemd can read.
	if _, err := LoadEnvFile(EnvFilePath(path)); err != nil {
		return Config{}, err
	}

	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Defaults only.
	case err != nil:
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	default:
		// Lists and maps from the file replace defaults wholesale, which is
		// what a user editing the file expects.
		cfg.Projects = nil
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
		cfg.Loaded = true
		// The default model ("sonnet") is a Claude Code alias: an API
		// provider must name its model explicitly instead of inheriting it.
		if cfg.Extractor.IsAPI() && !modelSet(raw, "extractor") {
			cfg.Extractor.Model = ""
		}
		if cfg.Reviewer.LLM().IsAPI() && !modelSet(raw, "reviewer") {
			cfg.Reviewer.Model = ""
		}
		if err := applyPreset(&cfg.Extractor.Type, &cfg.Extractor.Model, &cfg.Extractor.BaseURL, &cfg.Extractor.APIKeyEnv, modelSet(raw, "extractor")); err != nil {
			return Config{}, fmt.Errorf("config extractor: %w", err)
		}
		if err := applyPreset(&cfg.Reviewer.Type, &cfg.Reviewer.Model, &cfg.Reviewer.BaseURL, &cfg.Reviewer.APIKeyEnv, modelSet(raw, "reviewer")); err != nil {
			return Config{}, fmt.Errorf("config reviewer: %w", err)
		}
		if cfg.Reviewer.Type == "" {
			cfg.Reviewer.Type = ExtractorClaudeCLI
		}
		if cfg.Reviewer.Mode == "" {
			cfg.Reviewer.Mode = ReviewerSuggest
		}
	}

	if v := os.Getenv(EnvDatabaseURL); v != "" {
		cfg.DatabaseURL = v
	}
	if v := os.Getenv(EnvListen); v != "" {
		cfg.Listen = v
	}
	if v := os.Getenv(EnvOllamaURL); v != "" {
		cfg.Ollama.URL = v
	}
	if v := os.Getenv(EnvLogDir); v != "" {
		cfg.LogDir = v
	}
	if v := os.Getenv(EnvListenAllowAny); v != "" {
		allow, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("%s=%q: want a boolean", EnvListenAllowAny, v)
		}
		cfg.ListenAllowAny = allow
	}
	if err := cfg.expand(); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks invariants the rest of the program relies on.
func (c Config) Validate() error {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("config listen %q: %w", c.Listen, err)
	}
	// The daemon listens on loopback only. The container opt-in widens this
	// to the unspecified address (all interfaces of the container), never to
	// a specific non-loopback IP; the Host/Origin guard stays in force.
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	anyAddr := host == "" || (ip != nil && ip.IsUnspecified())
	switch {
	case loopback:
	case anyAddr && c.ListenAllowAny:
	case anyAddr:
		return fmt.Errorf("config listen %q: only loopback addresses are allowed (set %s=1 inside a container)", c.Listen, EnvListenAllowAny)
	default:
		return fmt.Errorf("config listen %q: only loopback addresses are allowed", c.Listen)
	}
	if c.DatabaseURL == "" {
		return errors.New("config database_url is empty")
	}
	if c.Extractor.BaseURL != "" {
		u, err := url.Parse(c.Extractor.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("config extractor.base_url %q: want an http(s) URL", c.Extractor.BaseURL)
		}
	}
	if err := c.Reviewer.Validate(); err != nil {
		return err
	}
	if c.Backup.Keep < 1 {
		return fmt.Errorf("config backup.keep %d: must be at least 1", c.Backup.Keep)
	}
	return nil
}

// modelSet reports whether the config file sets <section>.model.
func modelSet(raw []byte, section string) bool {
	var f map[string]any
	if yaml.Unmarshal(raw, &f) != nil {
		return false
	}
	sec, ok := f[section].(map[string]any)
	if !ok {
		return false
	}
	_, ok = sec["model"]
	return ok
}

func (c *Config) expand() error {
	for i, r := range c.Roots {
		p, err := ExpandHome(r)
		if err != nil {
			return err
		}
		c.Roots[i] = p
	}
	p, err := ExpandHome(c.LogDir)
	if err != nil {
		return err
	}
	c.LogDir = p
	if c.Backup.Dir, err = ExpandHome(c.Backup.Dir); err != nil {
		return err
	}
	return nil
}

// ExpandHome replaces a leading "~" with the user's home directory.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}
