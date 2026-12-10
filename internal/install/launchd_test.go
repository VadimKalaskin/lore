package install

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func launchdFixture(t *testing.T, loaded map[string]bool) (Launchd, *[][]string) {
	t.Helper()
	home := t.TempDir()
	var ran [][]string
	return Launchd{
		AgentsDir: filepath.Join(home, "Library", "LaunchAgents"),
		Bin:       "/opt/lore & co/bin/lore",
		Home:      home,
		LogDir:    filepath.Join(home, "Library", "Logs", "lore"),
		Path:      "/opt/homebrew/bin:/usr/bin:/bin",
		UID:       501,
		Run:       func(argv ...string) error { ran = append(ran, argv); return nil },
		Loaded:    func(label string) bool { return loaded[label] },
	}, &ran
}

func TestLaunchdRenderIsValidPlist(t *testing.T) {
	l, _ := launchdFixture(t, nil)
	l.Config = "/tmp/lore config.yaml"
	for _, label := range AgentLabels {
		out, err := l.Render(label)
		if err != nil {
			t.Fatal(err)
		}
		if err := xml.Unmarshal([]byte(out), new(struct{ XMLName xml.Name })); err != nil {
			t.Fatalf("%s: invalid XML: %v\n%s", label, err, out)
		}
		for _, want := range []string{"<string>" + label + "</string>", "/opt/lore &amp; co/bin/lore", "LORE_CONFIG", "/opt/homebrew/bin"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q", label, want)
			}
		}
		if plutil, err := exec.LookPath("plutil"); err == nil {
			path := filepath.Join(t.TempDir(), label+".plist")
			if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
				t.Fatal(err)
			}
			if b, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
				t.Fatalf("plutil -lint %s: %v\n%s", label, err, b)
			}
		}
	}
	serve, _ := l.Render(LabelServe)
	sync, _ := l.Render(LabelSync)
	backup, _ := l.Render(LabelBackup)
	if !strings.Contains(backup, "<string>backup</string>") ||
		!strings.Contains(backup, "<key>StartCalendarInterval</key>\n  <dict>\n    <key>Hour</key>\n    <integer>3</integer>") {
		t.Fatalf("backup agent must run `lore backup` daily at 03:00:\n%s", backup)
	}
	if !strings.Contains(sync, `<string>"$0" sync git; "$0" import docs</string>`) {
		t.Fatalf("sync agent must run sync git, then import docs:\n%s", sync)
	}
	if !strings.Contains(serve, "<key>KeepAlive</key>\n  <true/>") || !strings.Contains(sync, "<integer>600</integer>") {
		t.Fatal("serve must keep alive, sync must run every 600 s")
	}
	l.Config = ""
	if out, _ := l.Render(LabelServe); strings.Contains(out, "LORE_CONFIG") {
		t.Fatal("LORE_CONFIG must be omitted without --config")
	}
}

func TestLaunchdPlanAndApply(t *testing.T) {
	l, ran := launchdFixture(t, nil)
	p, err := l.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 3 || len(p.Commands) != 3 || p.Commands[0][1] != "bootstrap" || p.Commands[0][2] != "gui/501" {
		t.Fatalf("fresh plan = %+v", p)
	}
	if err := l.Apply(p); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 3 {
		t.Fatalf("ran = %v", *ran)
	}
	if _, err := os.Stat(l.LogDir); err != nil {
		t.Fatal("log dir not created")
	}
	entries, _ := os.ReadDir(l.AgentsDir)
	if len(entries) != 3 {
		t.Fatalf("LaunchAgents has stray files: %v", entries)
	}

	// Installed and loaded: nothing to do.
	l.Loaded = func(string) bool { return true }
	if p, _ := l.Plan(); !p.Empty() {
		t.Fatalf("second plan = %+v", p)
	}
	// Upgrade from two agents: only the backup agent is added.
	if err := os.Remove(l.plistPath(LabelBackup)); err != nil {
		t.Fatal(err)
	}
	l.Loaded = func(label string) bool { return label != LabelBackup }
	p, _ = l.Plan()
	if len(p.Files) != 1 || p.Files[0].Path != l.plistPath(LabelBackup) || len(p.Commands) != 1 || p.Commands[0][1] != "bootstrap" {
		t.Fatalf("upgrade plan = %+v", p)
	}
	if err := l.Apply(p); err != nil {
		t.Fatal(err)
	}
	l.Loaded = func(string) bool { return true }
	// Binary moved: rewrite and reload all agents.
	l.Bin = "/usr/local/bin/lore"
	p, _ = l.Plan()
	if len(p.Files) != 3 || len(p.Commands) != 6 || p.Commands[0][1] != "bootout" || p.Commands[0][2] != "gui/501/"+LabelServe {
		t.Fatalf("reload plan = %+v", p.Commands)
	}

	u := l.UninstallPlan()
	if len(u.Commands) != 3 || len(u.Remove) != 3 {
		t.Fatalf("uninstall plan = %+v", u)
	}
	if err := l.Apply(u); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(l.AgentsDir); len(entries) != 0 {
		t.Fatalf("plists left: %v", entries)
	}
}
