package install

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/VadimKalaskin/lore/deploy/systemd"
)

// Systemd user unit names.
const (
	UnitServe         = "lore.service"
	UnitSyncService   = "lore-sync.service"
	UnitSyncTimer     = "lore-sync.timer"
	UnitBackupService = "lore-backup.service"
	UnitBackupTimer   = "lore-backup.timer"
)

// SystemdUnits lists every managed unit file in install order.
var SystemdUnits = []string{UnitServe, UnitSyncService, UnitSyncTimer, UnitBackupService, UnitBackupTimer}

// SystemdStartUnits are the units that are enabled and started: the daemon
// and the two timers (the oneshot services are started by their timers).
var SystemdStartUnits = []string{UnitServe, UnitSyncTimer, UnitBackupTimer}

// SystemdLingerHint is printed after `lore install systemd`; lore never runs
// loginctl itself because enabling lingering is a system-wide decision.
const SystemdLingerHint = "hint: user units run only while you are logged in; to start lore at boot without a login session run\n" +
	"  loginctl enable-linger \"$USER\""

// Systemd installs systemd user units for the daemon, the periodic sync and
// the daily backup. Nothing is changed before Apply.
type Systemd struct {
	UnitDir string // ~/.config/systemd/user
	Bin     string // absolute path of the lore binary
	Home    string
	LogDir  string
	Config  string // passed as LORE_CONFIG when non-empty
	Path    string // PATH for the units (git, claude, docker)
	// Run executes a command (systemctl --user); Enabled and Active report
	// the state of a unit. All three are injected for tests.
	Run     func(argv ...string) error
	Enabled func(unit string) bool
	Active  func(unit string) bool
}

// SystemdUserDir returns the directory for user unit files:
// $XDG_CONFIG_HOME/systemd/user, or ~/.config/systemd/user.
func SystemdUserDir(home string, getenv func(string) string) string {
	if x := getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "systemd", "user")
	}
	return filepath.Join(home, ".config", "systemd", "user")
}

type unitData struct {
	Bin, Home, LogDir, Config, Path string
}

func (s Systemd) unitPath(unit string) string { return filepath.Join(s.UnitDir, unit) }

func systemctl(args ...string) []string { return append([]string{"systemctl", "--user"}, args...) }

// Render returns the unit file for unit.
func (s Systemd) Render(unit string) (string, error) {
	for _, p := range [][2]string{{"binary", s.Bin}, {"home", s.Home}, {"log dir", s.LogDir}} {
		if !filepath.IsAbs(p[1]) {
			return "", fmt.Errorf("systemd unit %s: %s path %q must be absolute", unit, p[0], p[1])
		}
	}
	tmpl, err := template.New(unit).Funcs(template.FuncMap{
		"exec": systemdExecArg,
		"env":  systemdEnv,
		"path": systemdPath,
	}).ParseFS(systemd.FS, unit+".tmpl")
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", unit, err)
	}
	var buf bytes.Buffer
	err = tmpl.ExecuteTemplate(&buf, unit+".tmpl", unitData{
		Bin: s.Bin, Home: s.Home, LogDir: s.LogDir, Config: s.Config, Path: s.Path,
	})
	if err != nil {
		return "", fmt.Errorf("render %s: %w", unit, err)
	}
	return buf.String(), nil
}

// Plan computes unit file writes and systemctl commands for install. Changed
// files trigger a daemon-reload; units that are not enabled or not running
// are enabled and started; running units whose file changed are restarted.
func (s Systemd) Plan() (Plan, error) {
	var p Plan
	changed := map[string]bool{}
	for _, unit := range SystemdUnits {
		path := s.unitPath(unit)
		after, err := s.Render(unit)
		if err != nil {
			return p, err
		}
		before, err := readOptional(path)
		if err != nil {
			return p, err
		}
		if before != after {
			changed[unit] = true
			p.Files = append(p.Files, FileChange{Path: path, Before: before, After: after})
		}
	}
	if len(changed) > 0 {
		p.Commands = append(p.Commands, systemctl("daemon-reload"))
	}
	var start, restart []string
	for _, unit := range SystemdStartUnits {
		switch {
		case !s.Enabled(unit) || !s.Active(unit):
			start = append(start, unit)
		case changed[unit]:
			// A changed oneshot service needs nothing beyond daemon-reload:
			// its next run uses the new file.
			restart = append(restart, unit)
		}
	}
	if len(start) > 0 {
		p.Commands = append(p.Commands, systemctl(append([]string{"enable", "--now"}, start...)...))
	}
	if len(restart) > 0 {
		p.Commands = append(p.Commands, systemctl(append([]string{"restart"}, restart...)...))
	}
	return p, nil
}

// UninstallPlan disables and stops the units and deletes their files; the
// final daemon-reload makes systemd forget them.
func (s Systemd) UninstallPlan() Plan {
	var p Plan
	var stop []string
	for _, unit := range SystemdStartUnits {
		if s.Enabled(unit) || s.Active(unit) {
			stop = append(stop, unit)
		}
	}
	if len(stop) > 0 {
		p.Commands = append(p.Commands, systemctl(append([]string{"disable", "--now"}, stop...)...))
	}
	for _, unit := range SystemdUnits {
		if _, err := os.Stat(s.unitPath(unit)); err == nil {
			p.Remove = append(p.Remove, s.unitPath(unit))
		}
	}
	if len(p.Remove) > 0 {
		p.Commands = append(p.Commands, systemctl("daemon-reload"))
	}
	return p
}

// Apply writes unit files, then runs the commands. Files listed in Remove are
// deleted right before the first daemon-reload (or at the end without one),
// so uninstall stops the units, deletes their files and then reloads.
func (s Systemd) Apply(p Plan) error {
	if err := os.MkdirAll(s.LogDir, 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}
	for _, f := range p.Files {
		// Unit files are generated, so no backup copies next to them.
		if err := writeAtomic(f.Path, f.After); err != nil {
			return err
		}
	}
	removed := false
	remove := func() error {
		removed = true
		for _, path := range p.Remove {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove %s: %w", path, err)
			}
		}
		return nil
	}
	for _, cmd := range p.Commands {
		if !removed && len(cmd) == 3 && cmd[2] == "daemon-reload" {
			if err := remove(); err != nil {
				return err
			}
		}
		if err := s.Run(cmd...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(cmd, " "), err)
		}
	}
	if !removed {
		return remove()
	}
	return nil
}

// systemdExecArg quotes one ExecStart= argument: double quotes with C-style
// escapes, and "%" and "$" doubled so systemd expands neither specifiers nor
// environment variables.
func systemdExecArg(s string) (string, error) {
	if err := unitValueOK(s); err != nil {
		return "", err
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$")
	return `"` + r.Replace(s) + `"`, nil
}

// systemdEnv renders the value of an Environment= setting for key=value.
func systemdEnv(key, value string) (string, error) {
	if err := unitValueOK(value); err != nil {
		return "", err
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	return `"` + key + "=" + r.Replace(value) + `"`, nil
}

// systemdPath renders a path setting (WorkingDirectory=, append:) taken
// verbatim by systemd except for "%" specifiers.
func systemdPath(s string) (string, error) {
	if err := unitValueOK(s); err != nil {
		return "", err
	}
	return strings.ReplaceAll(s, "%", "%%"), nil
}

func unitValueOK(s string) error {
	if strings.ContainsAny(s, "\n\r\x00") {
		return fmt.Errorf("value %q contains a line break or NUL, not allowed in a unit file", s)
	}
	return nil
}
