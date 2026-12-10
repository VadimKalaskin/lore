// Package install registers lore with Claude Code. It always shows a
// diff and applies changes only after the user confirms with "y".
package install

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Markers delimit the managed block in ~/.claude/CLAUDE.md.
const (
	BlockBegin = "<!-- lore:begin -->"
	BlockEnd   = "<!-- lore:end -->"
)

// ClaudeBlock is inserted verbatim into the global CLAUDE.md.
const ClaudeBlock = BlockBegin + `
## Lore
- Before a non-trivial task, call ` + "`lore_context`" + ` (project = current working directory, task = what you are about to do).
- Before an architectural choice, check ` + "`lore_search`" + `: the decision may already have been made.
- When the user makes a decision or sets a rule, save it with ` + "`lore_remember`" + `
  (kind=decision|convention) including the rationale. If you are not sure it is a decision, use ` + "`lore_propose`" + `.
- When you change a contract between projects (API, events, schemas), save ` + "`lore_remember`" + ` kind=change
  with ` + "`affects`" + ` links to the dependent projects.
- Never save secrets, tokens or personal data.
` + BlockEnd

// Claude describes where Claude Code keeps its configuration and how to
// change the MCP registration.
type Claude struct {
	// ClaudeDir is ~/.claude; ClaudeJSON is ~/.claude.json (MCP servers, user scope).
	ClaudeDir  string
	ClaudeJSON string
	// BinPath is the absolute path of the lore binary used in hook commands.
	BinPath string
	// MCPURL is the daemon's MCP endpoint.
	MCPURL string
	// RunClaude runs the claude CLI with args (injected for tests).
	RunClaude func(args ...string) error
	// HookTimeout is the per-hook timeout in seconds written to settings.json.
	HookTimeout int
}

// FileChange is a planned rewrite of one file.
type FileChange struct {
	Path   string
	Before string
	After  string
}

// Plan is everything an install would do. Commands are full argv lists.
type Plan struct {
	Files    []FileChange
	Remove   []string
	Commands [][]string
}

// Empty reports whether nothing needs to change.
func (p Plan) Empty() bool { return len(p.Files) == 0 && len(p.Remove) == 0 && len(p.Commands) == 0 }

// Plan computes the changes without touching anything.
func (c Claude) Plan() (Plan, error) {
	var p Plan
	settingsPath := filepath.Join(c.ClaudeDir, "settings.json")
	before, err := readOptional(settingsPath)
	if err != nil {
		return p, err
	}
	after, err := c.patchSettings(before)
	if err != nil {
		return p, fmt.Errorf("%s: %w", settingsPath, err)
	}
	if after != before {
		p.Files = append(p.Files, FileChange{Path: settingsPath, Before: before, After: after})
	}

	mdPath := filepath.Join(c.ClaudeDir, "CLAUDE.md")
	mdBefore, err := readOptional(mdPath)
	if err != nil {
		return p, err
	}
	if mdAfter := UpsertBlock(mdBefore); mdAfter != mdBefore {
		p.Files = append(p.Files, FileChange{Path: mdPath, Before: mdBefore, After: mdAfter})
	}

	current, err := c.registeredMCP()
	if err != nil {
		return p, err
	}
	add := []string{"claude", "mcp", "add", "--transport", "http", "lore", c.MCPURL, "--scope", "user"}
	switch current {
	case c.MCPURL:
	case "":
		p.Commands = append(p.Commands, add)
	default:
		p.Commands = append(p.Commands, []string{"claude", "mcp", "remove", "lore", "--scope", "user"}, add)
	}
	return p, nil
}

// Render writes the plan as diffs and commands.
func (p Plan) Render(w io.Writer) {
	if p.Empty() {
		fmt.Fprintln(w, "Already configured; nothing to do.")
		return
	}
	for _, f := range p.Files {
		fmt.Fprintf(w, "# %s\n%s\n", f.Path, UnifiedDiff(filepath.Base(f.Path), f.Before, f.After))
	}
	for _, path := range p.Remove {
		fmt.Fprintf(w, "# delete: %s\n", path)
	}
	for _, cmd := range p.Commands {
		fmt.Fprintf(w, "# run: %s\n", strings.Join(cmd, " "))
	}
}

// Confirm asks "Apply? [y/N]" and reports whether the answer was y/yes.
func Confirm(in io.Reader, out io.Writer) bool {
	fmt.Fprint(out, "Apply these changes? [y/N] ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// Apply writes files (keeping a timestamped backup of each existing one)
// and runs the commands.
func (c Claude) Apply(p Plan, now time.Time) error {
	for _, f := range p.Files {
		if err := writeWithBackup(f, now); err != nil {
			return err
		}
	}
	for _, cmd := range p.Commands {
		if err := c.RunClaude(cmd[1:]...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(cmd, " "), err)
		}
	}
	return nil
}

// hookSpec is one lore hook in settings.json.
type hookSpec struct {
	event   string
	command string
}

func (c Claude) hooks() []hookSpec {
	bin := shellQuote(c.BinPath)
	return []hookSpec{
		{event: "SessionStart", command: bin + " hook session-start"},
		{event: "SessionEnd", command: bin + " hook session-end"},
	}
}

// patchSettings adds or refreshes the lore hooks while leaving every other
// key and hook untouched (key order preserved).
func (c Claude) patchSettings(before string) (string, error) {
	root := newObject()
	if strings.TrimSpace(before) != "" {
		var err error
		if root, err = parseObject([]byte(before)); err != nil {
			return "", err
		}
	}
	hooks := newObject()
	if raw, ok := root.get("hooks"); ok {
		var err error
		if hooks, err = parseObject(raw); err != nil {
			return "", fmt.Errorf("hooks: %w", err)
		}
	}
	timeout := c.HookTimeout
	if timeout <= 0 {
		timeout = 2
	}
	for _, h := range c.hooks() {
		var groups []json.RawMessage
		if raw, ok := hooks.get(h.event); ok {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return "", fmt.Errorf("hooks.%s: %w", h.event, err)
			}
		}
		marker := strings.TrimPrefix(h.command, shellQuote(c.BinPath))
		group, err := json.Marshal(map[string]any{"hooks": []map[string]any{{
			"type": "command", "command": h.command, "timeout": timeout,
		}}})
		if err != nil {
			return "", err
		}
		replaced := false
		for i, g := range groups {
			if isLoreHook(g, marker) {
				groups[i] = group
				replaced = true
				break
			}
		}
		if !replaced {
			groups = append(groups, group)
		}
		// Join raw groups by hand: json.Marshal would HTML-escape the
		// user's untouched hooks ("<" → "\u003c").
		hooks.set(h.event, json.RawMessage("["+string(bytes.Join(rawSlices(groups), []byte(",")))+"]"))
	}
	hraw, err := hooks.marshal()
	if err != nil {
		return "", err
	}
	root.set("hooks", hraw)
	out, err := root.marshal()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, out, "", "  "); err != nil {
		return "", err
	}
	buf.WriteByte('\n')
	return buf.String(), nil
}

func rawSlices(rs []json.RawMessage) [][]byte {
	out := make([][]byte, len(rs))
	for i, r := range rs {
		out[i] = r
	}
	return out
}

// isLoreHook reports whether a matcher group contains a lore hook with
// the given subcommand (" hook session-start"), whatever the binary path.
func isLoreHook(group json.RawMessage, marker string) bool {
	var g struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(group, &g) != nil {
		return false
	}
	for _, h := range g.Hooks {
		if strings.HasSuffix(h.Command, marker) && strings.Contains(h.Command, "lore") {
			return true
		}
	}
	return false
}

// UpsertBlock inserts or replaces the managed block in a CLAUDE.md text.
func UpsertBlock(md string) string {
	if i := strings.Index(md, BlockBegin); i >= 0 {
		if j := strings.Index(md[i:], BlockEnd); j >= 0 {
			return md[:i] + ClaudeBlock + md[i+j+len(BlockEnd):]
		}
	}
	switch {
	case md == "":
		return ClaudeBlock + "\n"
	case strings.HasSuffix(md, "\n\n"):
		return md + ClaudeBlock + "\n"
	case strings.HasSuffix(md, "\n"):
		return md + "\n" + ClaudeBlock + "\n"
	default:
		return md + "\n\n" + ClaudeBlock + "\n"
	}
}

// registeredMCP returns the URL of the user-scope "lore" MCP server, or "".
func (c Claude) registeredMCP() (string, error) {
	raw, err := readOptional(c.ClaudeJSON)
	if err != nil || raw == "" {
		return "", err
	}
	var cfg struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return "", fmt.Errorf("parse %s: %w", c.ClaudeJSON, err)
	}
	if s, ok := cfg.MCPServers["lore"]; ok {
		if s.URL == "" {
			return "(unknown)", nil
		}
		return s.URL, nil
	}
	return "", nil
}

func readOptional(path string) (string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return string(b), nil
}

func writeWithBackup(f FileChange, now time.Time) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(f.Path); err == nil {
		mode = fi.Mode().Perm()
	}
	if f.Before != "" && !now.IsZero() {
		backup := f.Path + ".lore-backup-" + now.Format("20060102-150405")
		if err := os.WriteFile(backup, []byte(f.Before), mode); err != nil {
			return fmt.Errorf("backup %s: %w", f.Path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".lore-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(f.After); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.Path); err != nil {
		return fmt.Errorf("write %s: %w", f.Path, err)
	}
	return nil
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"$`\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
