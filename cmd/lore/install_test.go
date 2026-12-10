package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// runInstall executes `lore <args>` with only the install commands bound to a.
func runInstall(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "lore", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(newInstallCmd(a), newUninstallCmd(a))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

// isolateHome points HOME, XDG dirs and LORE_CONFIG at a temp dir so the
// commands never see the user's real files.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("LORE_CONFIG", filepath.Join(home, "missing.yaml"))
	t.Setenv("LORE_DATABASE_URL", "")
	t.Setenv("LORE_LISTEN", "")
	return home
}

func TestInstallRefusesOtherOS(t *testing.T) {
	isolateHome(t)
	cases := []struct {
		goos string
		args []string
		want string
	}{
		{"linux", []string{"install", "launchd", "--dry-run"}, "`lore install launchd` works only on darwin (this is linux); use `lore install systemd` instead"},
		{"linux", []string{"uninstall", "launchd"}, "`lore uninstall launchd` works only on darwin (this is linux); use `lore uninstall systemd` instead"},
		{"darwin", []string{"install", "systemd", "--dry-run"}, "`lore install systemd` works only on linux (this is darwin); use `lore install launchd` instead"},
		{"windows", []string{"uninstall", "systemd"}, "`lore uninstall systemd` works only on linux (this is windows)"},
	}
	for _, c := range cases {
		out, err := runInstall(t, &app{goos: c.goos}, c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: err = %v, want %q", c.goos, c.args, err, c.want)
		}
		if out != "" {
			t.Errorf("%s %v: refused command printed %q", c.goos, c.args, out)
		}
	}
}

func TestInstallSystemdDryRun(t *testing.T) {
	home := isolateHome(t)
	out, err := runInstall(t, &app{goos: "linux"}, "install", "systemd", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	for _, want := range []string{
		"# " + filepath.Join(unitDir, "lore.service"),
		"# " + filepath.Join(unitDir, "lore-backup.timer"),
		"+Restart=always",
		// The log dir default follows the real GOOS (config.DefaultLogDir).
		"+StandardOutput=append:" + home + "/",
		"# run: systemctl --user daemon-reload",
		"# run: systemctl --user enable --now lore.service lore-sync.timer lore-backup.timer",
		"loginctl enable-linger",
		"dry run: nothing changed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(unitDir); !os.IsNotExist(err) {
		t.Fatalf("dry run created %s", unitDir)
	}
	out, err = runInstall(t, &app{goos: "linux"}, "uninstall", "systemd", "--dry-run")
	if err != nil || !strings.Contains(out, "nothing to do.") {
		t.Fatalf("uninstall without units: %v\n%s", err, out)
	}
}
