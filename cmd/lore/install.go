package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/install"
)

func newInstallCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "install", Short: "Register lore with agent tools (shows a diff, asks before applying)"}
	var dryRun bool
	claude := &cobra.Command{
		Use:   "claude",
		Short: "Register the MCP server, SessionStart/SessionEnd hooks and the ~/.claude/CLAUDE.md block",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			if real, err := filepath.EvalSymlinks(bin); err == nil {
				bin = real
			}
			c := install.Claude{
				ClaudeDir:  filepath.Join(home, ".claude"),
				ClaudeJSON: filepath.Join(home, ".claude.json"),
				BinPath:    bin,
				MCPURL:     "http://" + cfg.Listen + "/mcp",
				RunClaude: func(args ...string) error {
					c := exec.CommandContext(cmd.Context(), "claude", args...)
					c.Stdout, c.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
					return c.Run()
				},
			}
			plan, err := c.Plan()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			plan.Render(out)
			if plan.Empty() {
				return nil
			}
			if dryRun {
				fmt.Fprintln(out, "dry run: nothing changed")
				return nil
			}
			if len(plan.Commands) > 0 {
				if _, err := exec.LookPath("claude"); err != nil {
					return errors.New("claude CLI not found in PATH; install Claude Code first")
				}
			}
			if !install.Confirm(cmd.InOrStdin(), out) {
				fmt.Fprintln(out, "aborted: nothing changed")
				return nil
			}
			if err := c.Apply(plan, time.Now()); err != nil {
				return err
			}
			fmt.Fprintln(out, "done; start the daemon with `lore serve` and open a new Claude Code session")
			return nil
		},
	}
	claude.Flags().BoolVar(&dryRun, "dry-run", false, "only print the diff and commands")
	cmd.AddCommand(claude, newLaunchdCmd(a, false))
	return cmd
}

func newUninstallCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "uninstall", Short: "Remove integrations installed by `lore install` (asks first)"}
	cmd.AddCommand(newLaunchdCmd(a, true))
	return cmd
}

// newLaunchdCmd builds `lore install launchd` or `lore uninstall launchd`.
func newLaunchdCmd(a *app, remove bool) *cobra.Command {
	var dryRun bool
	short := "Install launchd agents: io.github.vadimkalaskin.lore.serve (daemon, KeepAlive), io.github.vadimkalaskin.lore.sync (every 10 min), io.github.vadimkalaskin.lore.backup (daily 03:00)"
	if remove {
		short = "Stop and remove the lore launchd agents"
	}
	cmd := &cobra.Command{
		Use:   "launchd",
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			l, err := a.launchd(cmd, cfg.LogDir)
			if err != nil {
				return err
			}
			plan := install.Plan{}
			if remove {
				plan = l.UninstallPlan()
			} else if plan, err = l.Plan(); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			plan.Render(out)
			if plan.Empty() {
				return nil
			}
			if dryRun {
				fmt.Fprintln(out, "dry run: nothing changed")
				return nil
			}
			if !install.Confirm(cmd.InOrStdin(), out) {
				fmt.Fprintln(out, "aborted: nothing changed")
				return nil
			}
			if err := l.Apply(plan); err != nil {
				return err
			}
			if remove {
				fmt.Fprintln(out, "done; launchd agents removed")
			} else {
				fmt.Fprintf(out, "done; daemon logs in %s, check with `lore doctor`\n", cfg.LogDir)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print the diff and commands")
	return cmd
}

func (a *app) launchd(cmd *cobra.Command, logDir string) (install.Launchd, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return install.Launchd{}, err
	}
	bin, err := os.Executable()
	if err != nil {
		return install.Launchd{}, err
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	conf := ""
	if a.configPath != "" {
		if conf, err = filepath.Abs(a.configPath); err != nil {
			return install.Launchd{}, err
		}
	}
	return install.Launchd{
		AgentsDir: filepath.Join(home, "Library", "LaunchAgents"),
		Bin:       bin,
		Home:      home,
		LogDir:    logDir,
		Config:    conf,
		// launchd starts agents with a bare PATH; git, docker and claude live elsewhere.
		Path: strings.Join([]string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local", "bin"),
			"/usr/bin", "/bin", "/usr/sbin", "/sbin"}, ":"),
		UID: os.Getuid(),
		Run: func(argv ...string) error {
			c := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
			c.Stdout, c.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return c.Run()
		},
		Loaded: func(label string) bool { return launchdLoaded(label) },
	}, nil
}

// launchdLoaded reports whether label is loaded in the user's GUI domain.
func launchdLoaded(label string) bool {
	return exec.Command("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)).Run() == nil
}
