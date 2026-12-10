// Package config loads ~/.config/lore/config.yaml and applies defaults.
package config

import (
	"errors"
	"fmt"
	"net"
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

// ExtractorConfig configures the LLM extractor (phase P4).
type ExtractorConfig struct {
	Type            string `yaml:"type"`
	MinSessionTurns int    `yaml:"min_session_turns"`
	DailyLimit      int    `yaml:"daily_limit"`
	// Model is passed to `claude -p --model`; empty uses the Claude Code default.
	Model string `yaml:"model"`
	// Timeout bounds one `claude -p` run, e.g. "15m". Long sessions need
	// several minutes; zero or negative falls back to the extractor default.
	Timeout time.Duration `yaml:"timeout"`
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
	if c.Backup.Keep < 1 {
		return fmt.Errorf("config backup.keep %d: must be at least 1", c.Backup.Keep)
	}
	return nil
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
