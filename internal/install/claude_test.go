package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (Claude, *[][]string) {
	t.Helper()
	home := t.TempDir()
	var ran [][]string
	c := Claude{
		ClaudeDir:  filepath.Join(home, ".claude"),
		ClaudeJSON: filepath.Join(home, ".claude.json"),
		BinPath:    "/opt/lore/bin/lore",
		MCPURL:     "http://127.0.0.1:7777/mcp",
		RunClaude:  func(args ...string) error { ran = append(ran, args); return nil },
	}
	if err := os.MkdirAll(c.ClaudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return c, &ran
}

const existingSettings = `{
  "model": "opus",
  "permissions": {
    "allow": [
      "Bash(go test:*)"
    ]
  },
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "type": "command",
            "command": "echo '<hello>' && other-tool"
          }
        ]
      }
    ]
  }
}
`

func TestPlanFreshInstall(t *testing.T) {
	c, _ := fixture(t)
	p, err := c.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 2 || len(p.Commands) != 1 {
		t.Fatalf("plan = %+v", p)
	}
	settings := p.Files[0].After
	for _, want := range []string{`"SessionStart"`, `"SessionEnd"`, `/opt/lore/bin/lore hook session-start`, `"timeout": 2`} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings missing %s:\n%s", want, settings)
		}
	}
	if got := p.Files[1].After; got != ClaudeBlock+"\n" {
		t.Errorf("CLAUDE.md = %q", got)
	}
	if strings.Join(p.Commands[0], " ") != "claude mcp add --transport http lore http://127.0.0.1:7777/mcp --scope user" {
		t.Errorf("command = %v", p.Commands[0])
	}
	var buf bytes.Buffer
	p.Render(&buf)
	if !strings.Contains(buf.String(), "+++ b/settings.json") || !strings.Contains(buf.String(), "# run: claude mcp add") {
		t.Errorf("render:\n%s", buf.String())
	}
}

func TestPlanPreservesExistingAndIsIdempotent(t *testing.T) {
	c, ran := fixture(t)
	settingsPath := filepath.Join(c.ClaudeDir, "settings.json")
	mdPath := filepath.Join(c.ClaudeDir, "CLAUDE.md")
	if err := os.WriteFile(settingsPath, []byte(existingSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdPath, []byte("# My rules\n- be nice\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := c.Plan()
	if err != nil {
		t.Fatal(err)
	}
	after := p.Files[0].After
	if !strings.HasPrefix(after, "{\n  \"model\": \"opus\",\n  \"permissions\"") {
		t.Fatalf("key order changed:\n%s", after)
	}
	if !strings.Contains(after, `"command": "echo '<hello>' && other-tool"`) || !strings.Contains(after, `"matcher": "startup"`) {
		t.Fatalf("existing hook altered:\n%s", after)
	}
	diff := UnifiedDiff("settings.json", p.Files[0].Before, after)
	if strings.Contains(diff, "-  \"model\"") || strings.Contains(diff, "other-tool\"\n-") {
		t.Fatalf("diff touches unrelated lines:\n%s", diff)
	}

	if err := c.Apply(p, time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 1 {
		t.Fatalf("commands run: %v", *ran)
	}
	if fi, _ := os.Stat(settingsPath); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	if b, err := os.ReadFile(settingsPath + ".lore-backup-20261019-120000"); err != nil || string(b) != existingSettings {
		t.Fatalf("backup: %v", err)
	}
	md, _ := os.ReadFile(mdPath)
	if !strings.HasPrefix(string(md), "# My rules\n- be nice\n\n"+BlockBegin) {
		t.Fatalf("CLAUDE.md = %q", md)
	}

	// Pretend the MCP server is registered now; a second plan is empty.
	if err := os.WriteFile(c.ClaudeJSON, []byte(`{"mcpServers":{"lore":{"type":"http","url":"http://127.0.0.1:7777/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p2, err := c.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if !p2.Empty() {
		t.Fatalf("second plan not empty: %+v", p2)
	}

	// Moving the binary updates the existing hook instead of adding one.
	c.BinPath = "/usr/local/bin/lore"
	p3, _ := c.Plan()
	if len(p3.Files) != 1 || strings.Count(p3.Files[0].After, "hook session-start") != 1 ||
		!strings.Contains(p3.Files[0].After, "/usr/local/bin/lore hook session-start") {
		t.Fatalf("p3 = %+v", p3.Files)
	}
}

func TestPlanReRegistersChangedURL(t *testing.T) {
	c, _ := fixture(t)
	if err := os.WriteFile(c.ClaudeJSON, []byte(`{"mcpServers":{"lore":{"type":"http","url":"http://127.0.0.1:9999/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := c.Plan()
	if len(p.Commands) != 2 || p.Commands[0][2] != "remove" || p.Commands[1][2] != "add" {
		t.Fatalf("commands = %v", p.Commands)
	}
}

func TestUpsertBlockReplaces(t *testing.T) {
	old := "intro\n" + BlockBegin + "\nold text\n" + BlockEnd + "\noutro\n"
	got := UpsertBlock(old)
	if got != "intro\n"+ClaudeBlock+"\noutro\n" {
		t.Fatalf("got %q", got)
	}
	if UpsertBlock(got) != got {
		t.Fatal("not idempotent")
	}
}

func TestConfirm(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		if got := Confirm(strings.NewReader(in), &bytes.Buffer{}); got != want {
			t.Errorf("Confirm(%q) = %v", in, got)
		}
	}
}

func TestUnifiedDiff(t *testing.T) {
	if UnifiedDiff("x", "a\n", "a\n") != "" {
		t.Fatal("equal texts must give empty diff")
	}
	d := UnifiedDiff("x", "a\nb\nc\n", "a\nB\nc\nd\n")
	want := "--- a/x\n+++ b/x\n@@ -1,3 +1,4 @@\n a\n-b\n+B\n c\n+d\n"
	if d != want {
		t.Fatalf("diff:\n%s\nwant:\n%s", d, want)
	}
	if d := UnifiedDiff("new", "", "x\n"); !strings.HasPrefix(d, "--- /dev/null\n+++ b/new\n@@ -0,0 +1,1 @@\n+x") {
		t.Fatalf("new-file diff:\n%s", d)
	}
}
