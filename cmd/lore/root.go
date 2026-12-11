package main

import (
	"fmt"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/llm"
	"github.com/VadimKalaskin/lore/internal/service"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

// app carries state shared by subcommands.
type app struct {
	configPath string
	// svc replaces the configured database in tests (openService).
	svc *service.Service
	// goos overrides runtime.GOOS in tests of OS-specific commands.
	goos string
	// reviewLLM replaces the reviewer's model in tests.
	reviewLLM llm.Client
}

// hostOS returns the operating system the commands act for.
func (a *app) hostOS() string {
	if a.goos != "" {
		return a.goos
	}
	return runtime.GOOS
}

// requireOS refuses a command meant for another operating system.
func (a *app) requireOS(want, command, alternative string) error {
	if got := a.hostOS(); got != want {
		return fmt.Errorf("`lore %s` works only on %s (this is %s); use `lore %s` instead", command, want, got, alternative)
	}
	return nil
}

func (a *app) loadConfig() (config.Config, error) {
	return config.Load(a.configPath)
}

func newRootCmd() *cobra.Command {
	a := &app{}
	root := &cobra.Command{
		Use:           "lore",
		Short:         "Personal knowledge graph for agents (MCP) and humans (web UI)",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&a.configPath, "config", "", "config file (default $LORE_CONFIG or ~/.config/lore/config.yaml)")
	root.AddCommand(
		newMigrateCmd(a),
		newDoctorCmd(a),
		newRememberCmd(a),
		newSearchCmd(a),
		newGetCmd(a),
		newUpdateCmd(a),
		newSupersedeCmd(a),
		newContextCmd(a),
		newConventionsCmd(a),
		newProjectsCmd(a),
		newServeCmd(a),
		newHookCmd(a),
		newInstallCmd(a),
		newUninstallCmd(a),
		newImportCmd(a),
		newSyncCmd(a),
		newQueueCmd(a),
		newReviewCmd(a),
		newEmbedCmd(a),
		newEvalCmd(a),
		newBackupCmd(a),
		newRestoreCmd(a),
		newExportCmd(a),
		newPlanCmd(a),
		newPromiseCmd(a),
		newDemoCmd(a),
	)
	return root
}
