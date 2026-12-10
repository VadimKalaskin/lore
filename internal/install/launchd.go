package install

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"text/template"
	"time"

	"github.com/VadimKalaskin/lore/deploy/launchd"
)

// Launchd agent labels.
const (
	LabelServe  = "io.github.vadimkalaskin.lore.serve"
	LabelSync   = "io.github.vadimkalaskin.lore.sync"
	LabelBackup = "io.github.vadimkalaskin.lore.backup"
)

// AgentLabels lists the managed agents in install order.
var AgentLabels = []string{LabelServe, LabelSync, LabelBackup}

// Launchd installs the per-user launchd agents for the daemon, the periodic
// sync and the daily backup. Nothing is changed before Apply.
type Launchd struct {
	AgentsDir string // ~/Library/LaunchAgents
	Bin       string // absolute path of the lore binary
	Home      string
	LogDir    string
	Config    string // passed as LORE_CONFIG when non-empty
	Path      string // PATH for the agents (git, claude, docker live outside launchd's default)
	UID       int
	// Run executes a command (launchctl); Loaded reports whether a label is
	// loaded in the user's GUI domain. Both are injected for tests.
	Run    func(argv ...string) error
	Loaded func(label string) bool
}

type plistData struct {
	Label, Bin, Home, LogDir, Config, Path string
}

func (l Launchd) plistPath(label string) string { return filepath.Join(l.AgentsDir, label+".plist") }

func (l Launchd) domain() string { return "gui/" + strconv.Itoa(l.UID) }

// Render returns the plist for label.
func (l Launchd) Render(label string) (string, error) {
	tmpl, err := template.New(label).Funcs(template.FuncMap{"x": xmlEscape}).
		ParseFS(launchd.FS, label+".plist.tmpl")
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", label, err)
	}
	var buf bytes.Buffer
	err = tmpl.ExecuteTemplate(&buf, label+".plist.tmpl", plistData{
		Label: label, Bin: l.Bin, Home: l.Home, LogDir: l.LogDir, Config: l.Config, Path: l.Path,
	})
	if err != nil {
		return "", fmt.Errorf("render %s: %w", label, err)
	}
	return buf.String(), nil
}

// Plan computes plist writes and launchctl commands for install. A changed
// plist of a loaded agent is booted out and bootstrapped again.
func (l Launchd) Plan() (Plan, error) {
	var p Plan
	for _, label := range AgentLabels {
		path := l.plistPath(label)
		after, err := l.Render(label)
		if err != nil {
			return p, err
		}
		before, err := readOptional(path)
		if err != nil {
			return p, err
		}
		changed := before != after
		loaded := l.Loaded(label)
		if changed {
			p.Files = append(p.Files, FileChange{Path: path, Before: before, After: after})
		}
		if changed && loaded {
			p.Commands = append(p.Commands, []string{"launchctl", "bootout", l.domain() + "/" + label})
		}
		if changed || !loaded {
			p.Commands = append(p.Commands, []string{"launchctl", "bootstrap", l.domain(), path})
		}
	}
	return p, nil
}

// UninstallPlan boots out loaded agents and deletes their plists.
func (l Launchd) UninstallPlan() Plan {
	var p Plan
	for _, label := range AgentLabels {
		if l.Loaded(label) {
			p.Commands = append(p.Commands, []string{"launchctl", "bootout", l.domain() + "/" + label})
		}
		if _, err := os.Stat(l.plistPath(label)); err == nil {
			p.Remove = append(p.Remove, l.plistPath(label))
		}
	}
	return p
}

// Apply writes plists, removes files and runs commands, in that order for
// install (bootstrap needs the file) and commands-first for uninstall.
func (l Launchd) Apply(p Plan) error {
	if err := os.MkdirAll(l.LogDir, 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}
	for _, f := range p.Files {
		// Plists are generated, so no backup: a stray *.lore-backup file in
		// LaunchAgents could be picked up by launchd.
		if err := writeAtomic(f.Path, f.After); err != nil {
			return err
		}
	}
	for _, cmd := range p.Commands {
		if err := l.Run(cmd...); err != nil {
			return fmt.Errorf("%v: %w", cmd, err)
		}
	}
	for _, path := range p.Remove {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	return nil
}

func writeAtomic(path, content string) error {
	return writeWithBackup(FileChange{Path: path, After: content}, time.Time{})
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
