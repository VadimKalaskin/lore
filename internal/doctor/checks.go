package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/install"
	"github.com/VadimKalaskin/lore/internal/llm"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// ConfigCheck reports which config file is in effect.
func ConfigCheck(cfg config.Config) Check {
	return Check{Name: "config", Run: func(context.Context) (Status, string) {
		if !cfg.Loaded {
			return OK, fmt.Sprintf("%s not found, using defaults", cfg.Path)
		}
		return OK, cfg.Path
	}}
}

// PostgresCheck verifies connectivity, extensions and migration state.
// pool may be nil when the connection failed; connErr then explains why.
func PostgresCheck(pool *pgxpool.Pool, connErr error) Check {
	return Check{Name: "postgres", Run: func(ctx context.Context) (Status, string) {
		if pool == nil {
			return Fail, fmt.Sprintf("%v\nstart it: docker compose -f deploy/docker-compose.yml up -d", connErr)
		}
		var version string
		if err := pool.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
			return Fail, err.Error()
		}
		cur, latest, err := store.MigrationStatus(ctx, pool)
		if err != nil {
			return Fail, err.Error()
		}
		if cur < latest {
			return Fail, fmt.Sprintf("PostgreSQL %s, migrations %d/%d pending: run `lore migrate`", version, cur, latest)
		}
		var exts []string
		rows, err := pool.Query(ctx, "SELECT extname || ' ' || extversion FROM pg_extension WHERE extname IN ('vector','pg_trgm') ORDER BY 1")
		if err != nil {
			return Fail, err.Error()
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return Fail, err.Error()
			}
			exts = append(exts, s)
		}
		if err := rows.Err(); err != nil {
			return Fail, err.Error()
		}
		if len(exts) < 2 {
			return Fail, fmt.Sprintf("PostgreSQL %s: extensions missing (have %v)", version, exts)
		}
		return OK, fmt.Sprintf("PostgreSQL %s, schema v%d, %s", version, cur, strings.Join(exts, ", "))
	}}
}

// OllamaCheck verifies Ollama is reachable and the embedding model is pulled.
// Ollama is optional at runtime (search degrades to FTS), so problems are WARN.
func OllamaCheck(cfg config.OllamaConfig, client *http.Client) Check {
	return Check{Name: "ollama", Run: func(ctx context.Context) (Status, string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.URL, "/")+"/api/tags", nil)
		if err != nil {
			return Warn, err.Error()
		}
		resp, err := client.Do(req)
		if err != nil {
			return Warn, fmt.Sprintf("unreachable at %s (search will run in degraded FTS mode): %v\ninstall: %s && ollama pull %s", cfg.URL, err, ollamaInstall(runtime.GOOS), cfg.Model)
		}
		defer resp.Body.Close()
		var tags struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
			return Warn, fmt.Sprintf("bad /api/tags response: %v", err)
		}
		for _, m := range tags.Models {
			if m.Name == cfg.Model || strings.HasPrefix(m.Name, cfg.Model+":") {
				return OK, fmt.Sprintf("%s, model %s", cfg.URL, m.Name)
			}
		}
		return Warn, fmt.Sprintf("model %s not pulled: ollama pull %s", cfg.Model, cfg.Model)
	}}
}

// ollamaInstall is the install command suggested for goos.
func ollamaInstall(goos string) string {
	if goos == "linux" {
		return "curl -fsSL https://ollama.com/install.sh | sh"
	}
	return "brew install ollama"
}

// ClaudeCLICheck verifies the `claude` binary used by the extractor exists.
func ClaudeCLICheck() Check {
	return Check{Name: "claude cli", Run: func(ctx context.Context) (Status, string) {
		path, err := exec.LookPath("claude")
		if err != nil {
			return Warn, "claude not found in PATH (needed for the claude_cli extractor and `lore install claude`)"
		}
		out, err := exec.CommandContext(ctx, path, "--version").Output()
		if err != nil {
			return Warn, fmt.Sprintf("%s --version: %v", path, err)
		}
		return OK, fmt.Sprintf("%s (%s)", strings.TrimSpace(string(out)), path)
	}}
}

// ExtractorCheck verifies the configured extractor: the claude binary for
// claude_cli; model, base URL and the API key env var for openai and
// anthropic. It never prints the key and makes no API calls. Extraction is
// optional (the rest of lore works without it), so problems are WARN.
func ExtractorCheck(cfg config.ExtractorConfig) Check {
	return LLMCheck(cfg.LLM(), "extraction")
}

// ReviewerCheck verifies the configured LLM inbox reviewer the same way
// (ADR-0009); the reviewer is optional, so problems are WARN.
func ReviewerCheck(cfg config.ReviewerConfig) Check {
	c := LLMCheck(cfg.LLM(), "the inbox reviewer")
	if cfg.Type == "" || cfg.Type == config.ExtractorClaudeCLI {
		c.Name = "reviewer"
		run := c.Run
		c.Run = func(ctx context.Context) (Status, string) {
			st, detail := run(ctx)
			model := cfg.Model
			if model == "" {
				model = "default"
			}
			return st, fmt.Sprintf("claude_cli, model %s, mode %s: %s", model, cfg.Mode, detail)
		}
	}
	return c
}

// LLMCheck verifies one model provider: the claude binary for claude_cli;
// model, base URL and the API key env var for openai and anthropic. It
// never prints the key and makes no API calls. what names the feature in
// the noop message.
func LLMCheck(cfg config.LLMConfig, what string) Check {
	name := cfg.Section
	if name == "" {
		name = "llm"
	}
	switch cfg.Type {
	case "", config.ExtractorClaudeCLI:
		return ClaudeCLICheck()
	case config.ExtractorNoop:
		return Check{Name: name, Run: func(context.Context) (Status, string) {
			return OK, "noop: " + what + " disabled"
		}}
	}
	return Check{Name: name, Run: func(context.Context) (Status, string) {
		if _, err := llm.New(cfg); err != nil {
			return Warn, err.Error()
		}
		if !cfg.IsAPI() {
			return Warn, fmt.Sprintf("unsupported %s type %q", name, cfg.Type)
		}
		base, env := cfg.ResolvedBaseURL(), cfg.ResolvedAPIKeyEnv()
		msg := fmt.Sprintf("%s, model %s at %s", cfg.Type, cfg.Model, base)
		if strings.TrimSpace(os.Getenv(env)) != "" {
			return OK, msg + ", key from $" + env
		}
		if cfg.Type == config.ExtractorOpenAI && config.IsLoopbackURL(base) {
			return OK, msg + ", no key (local server)"
		}
		return Warn, fmt.Sprintf("%s: $%s is not set (add it to ~/.config/lore/env or the environment of `lore serve`, or set %s.api_key_env)", msg, env, name)
	}}
}

// DaemonCheck probes the daemon's health endpoint.
func DaemonCheck(listen string, client *http.Client) Check {
	return Check{Name: "daemon", Run: func(ctx context.Context) (Status, string) {
		url := "http://" + listen + "/api/v1/health"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return Warn, err.Error()
		}
		resp, err := client.Do(req)
		if err != nil {
			return Warn, fmt.Sprintf("not running at %s (hooks fall back to empty output): start `lore serve`", listen)
		}
		defer resp.Body.Close()
		var h struct {
			Status  string `json:"status"`
			Version string `json:"version"`
			DB      string `json:"db"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&h)
		if resp.StatusCode != http.StatusOK {
			return Warn, fmt.Sprintf("%s: %s (db: %s)", listen, resp.Status, h.DB)
		}
		return OK, fmt.Sprintf("http://%s, version %s", listen, h.Version)
	}}
}

// ClaudeIntegrationCheck verifies hooks, MCP registration and the CLAUDE.md
// block written by `lore install claude`. It only reads files.
func ClaudeIntegrationCheck(home, mcpURL string) Check {
	return Check{Name: "claude code", Run: func(context.Context) (Status, string) {
		var missing []string
		settings, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
		if !strings.Contains(string(settings), "hook session-start") {
			missing = append(missing, "SessionStart hook")
		}
		if !strings.Contains(string(settings), "hook session-end") {
			missing = append(missing, "SessionEnd hook")
		}
		md, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
		if !strings.Contains(string(md), "<!-- lore:begin -->") {
			missing = append(missing, "CLAUDE.md block")
		}
		var cj struct {
			MCPServers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		raw, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
		_ = json.Unmarshal(raw, &cj)
		if s, ok := cj.MCPServers["lore"]; !ok {
			missing = append(missing, "MCP server")
		} else if s.URL != mcpURL {
			missing = append(missing, fmt.Sprintf("MCP server URL (%s, want %s)", s.URL, mcpURL))
		}
		if len(missing) > 0 {
			return Warn, "not configured: " + strings.Join(missing, ", ") + "; run `lore install claude`"
		}
		return OK, "MCP server, hooks and CLAUDE.md block installed"
	}}
}

// LaunchdCheck reports whether the launchd agents are installed and loaded.
// loaded may be nil (then only the plist files are checked).
func LaunchdCheck(home string, loaded func(label string) bool) Check {
	return Check{Name: "launchd", Run: func(context.Context) (Status, string) {
		var problems []string
		for _, label := range []string{"io.github.vadimkalaskin.lore.serve", "io.github.vadimkalaskin.lore.sync", "io.github.vadimkalaskin.lore.backup"} {
			if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", label+".plist")); err != nil {
				problems = append(problems, label+" not installed")
			} else if loaded != nil && !loaded(label) {
				problems = append(problems, label+" not loaded")
			}
		}
		if len(problems) > 0 {
			return Warn, strings.Join(problems, ", ") + "; run `lore install launchd`"
		}
		return OK, "serve, sync and backup agents installed and loaded"
	}}
}

// SystemdCheck reports whether the systemd user units are installed in
// unitDir and the daemon and both timers are active. active may be nil (then
// only the unit files are checked).
func SystemdCheck(unitDir string, active func(unit string) bool) Check {
	return Check{Name: "systemd", Run: func(context.Context) (Status, string) {
		var problems []string
		for _, unit := range install.SystemdUnits {
			if _, err := os.Stat(filepath.Join(unitDir, unit)); err != nil {
				problems = append(problems, unit+" not installed")
			}
		}
		if active != nil {
			for _, unit := range install.SystemdStartUnits {
				if !active(unit) {
					problems = append(problems, unit+" not active")
				}
			}
		}
		if len(problems) > 0 {
			return Warn, strings.Join(problems, ", ") + "; run `lore install systemd`"
		}
		return OK, "lore.service, lore-sync.timer and lore-backup.timer installed and active"
	}}
}

const launchdBackupHint = "check the io.github.vadimkalaskin.lore.backup agent (~/Library/Logs/lore/backup.err.log)"

// BackupHint tells where to look when the daily backup is stale on goos.
func BackupHint(goos, logDir string) string {
	if goos == "linux" {
		return fmt.Sprintf("check lore-backup.timer (`systemctl --user status lore-backup.timer lore-backup.service`, %s)",
			filepath.Join(logDir, "backup.err.log"))
	}
	return launchdBackupHint
}

// BackupCheck warns when the newest daily dump in dir (lore-YYYYMMDD.dump)
// is missing or older than two days: the daily agent is not doing its job.
func BackupCheck(dir string, now time.Time) Check {
	return BackupCheckHint(dir, now, launchdBackupHint)
}

// BackupCheckHint is BackupCheck with an OS-specific hint (see BackupHint).
func BackupCheckHint(dir string, now time.Time, hint string) Check {
	return Check{Name: "backup", Run: func(context.Context) (Status, string) {
		matches, err := filepath.Glob(filepath.Join(dir, "lore-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9].dump"))
		if err != nil || len(matches) == 0 {
			return Warn, "no dumps in " + dir + "; run `lore backup`"
		}
		var newest time.Time
		for _, m := range matches {
			if fi, err := os.Stat(m); err == nil && fi.ModTime().After(newest) {
				newest = fi.ModTime()
			}
		}
		age := now.Sub(newest)
		msg := fmt.Sprintf("%d dumps in %s, newest %s ago", len(matches), dir, age.Round(time.Minute))
		if age > 48*time.Hour {
			return Warn, msg + "; " + hint
		}
		return OK, msg
	}}
}

// ConflictsCheck lists same-level convention conflicts.
func ConflictsCheck(svc *service.Service) Check {
	return Check{Name: "conventions", Run: func(ctx context.Context) (Status, string) {
		if svc == nil {
			return Warn, "skipped: no database"
		}
		cs, err := svc.ConventionConflicts(ctx)
		if err != nil {
			return Fail, err.Error()
		}
		if len(cs) == 0 {
			return OK, "no conflicts"
		}
		lines := make([]string, len(cs))
		for i, c := range cs {
			ids := make([]string, len(c.IDs))
			for j, id := range c.IDs {
				ids[j] = id.String()
			}
			lines[i] = fmt.Sprintf("conflict %s/%s at %s level: %s", c.Category, c.Key, c.Level, strings.Join(ids, ", "))
		}
		return Warn, strings.Join(lines, "\n")
	}}
}

// QueueCheck summarises nodes, background jobs and the embedding backlog.
func QueueCheck(svc *service.Service) Check {
	return Check{Name: "data", Run: func(ctx context.Context) (Status, string) {
		if svc == nil {
			return Warn, "skipped: no database"
		}
		q := svc.Store().Q()
		nodes, err := q.CountNodesByStatus(ctx)
		if err != nil {
			return Fail, err.Error()
		}
		byStatus := map[string]int{}
		total := 0
		for _, r := range nodes {
			byStatus[r.Status] += int(r.N)
			total += int(r.N)
		}
		jobs, err := q.CountJobsByStatus(ctx)
		if err != nil {
			return Fail, err.Error()
		}
		queued := 0
		failed := 0
		for _, j := range jobs {
			switch j.Status {
			case "queued", "running":
				queued += int(j.N)
			case "failed":
				failed += int(j.N)
			}
		}
		emb, err := svc.Store().EmbeddingCounts(ctx)
		if err != nil {
			return Fail, err.Error()
		}
		st := OK
		if failed > 0 || emb["failed"] > 0 {
			st = Warn
		}
		msg := fmt.Sprintf("%d nodes (%d active, %d draft, %d superseded); jobs: %d queued, %d failed; embeddings: %d done, %d pending, %d failed",
			total, byStatus["active"], byStatus["draft"], byStatus["superseded"], queued, failed,
			emb["done"], emb["pending"], emb["failed"])
		if failed > 0 {
			msg += " (failed jobs: lore queue failed, then retry or purge)"
		}
		if emb["failed"] > 0 {
			msg += " (lore embed --retry-failed)"
		}
		return st, msg
	}}
}
