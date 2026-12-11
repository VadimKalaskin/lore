package main

import (
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/doctor"
	"github.com/VadimKalaskin/lore/internal/install"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

func newDoctorCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check PostgreSQL, Ollama, claude CLI, daemon, Claude Code hooks, launchd/systemd, backups, convention conflicts and the queue",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			pool, connErr := store.OpenPool(ctx, cfg.DatabaseURL)
			if pool != nil {
				defer pool.Close()
			}
			var svc *service.Service
			if pool != nil {
				svc = service.New(store.New(pool))
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			client := &http.Client{Timeout: 3 * time.Second}
			checks := []doctor.Check{
				doctor.ConfigCheck(cfg),
				doctor.PostgresCheck(pool, connErr),
				doctor.OllamaCheck(cfg.Ollama, client),
				doctor.ExtractorCheck(cfg.Extractor),
				doctor.ReviewerCheck(cfg.Reviewer),
				doctor.DaemonCheck(cfg.Listen, client),
				doctor.ClaudeIntegrationCheck(home, "http://"+cfg.Listen+"/mcp"),
			}
			switch a.hostOS() {
			case "darwin":
				checks = append(checks, doctor.LaunchdCheck(home, launchdLoaded))
			case "linux":
				checks = append(checks, doctor.SystemdCheck(install.SystemdUserDir(home, os.Getenv), systemdActive))
			}
			checks = append(checks, doctor.BackupCheckHint(cfg.Backup.Dir, time.Now(), doctor.BackupHint(a.hostOS(), cfg.LogDir)))
			if pool != nil && connErr == nil {
				checks = append(checks, doctor.ConflictsCheck(svc), doctor.QueueCheck(svc))
			}
			results := doctor.Run(ctx, checks, 5*time.Second)
			if !doctor.Print(cmd.OutOrStdout(), results) {
				return errors.New("some checks failed")
			}
			return nil
		},
	}
}
