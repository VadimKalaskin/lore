package main

import (
	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/service"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

// app carries state shared by subcommands.
type app struct {
	configPath string
	// svc replaces the configured database in tests (openService).
	svc *service.Service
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
	)
	return root
}
