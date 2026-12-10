package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/backup"
	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/install"
)

func backupTool(cfg config.Config) backup.Tool {
	return backup.Tool{Container: cfg.Backup.Container, DatabaseURL: cfg.DatabaseURL, Run: backup.ExecRunner}
}

func newBackupCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "backup",
		Short: "pg_dump the database to backup.dir/lore-YYYYMMDD.dump and keep the newest backup.keep dumps",
		Long: `Dumps the database of database_url in pg_dump custom format with the pg_dump of the
backup.container Docker container (no local PostgreSQL client needed). The file is written
atomically; a second run on the same day replaces that day's dump. Run daily by the
io.github.vadimkalaskin.lore.backup launchd agent.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			res, err := backupTool(cfg).Backup(cmd.Context(), cfg.Backup.Dir, time.Now(), cfg.Backup.Keep)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s %s (%d bytes)\n", time.Now().Format(time.RFC3339), res.Path, res.Size)
			for _, p := range res.Removed {
				fmt.Fprintf(out, "rotated out %s\n", p)
			}
			return nil
		},
	}
}

func newRestoreCmd(a *app) *cobra.Command {
	var yes, noSafety bool
	cmd := &cobra.Command{
		Use:   "restore <file.dump>",
		Short: "Restore a `lore backup` dump into the database of database_url (asks first)",
		Long: `Replaces the contents of the database named by database_url with a dump made by
` + "`lore backup`" + `, in one transaction (pg_restore --clean --single-transaction of the
backup.container container). Before that the current database is dumped to
backup.dir/lore-pre-restore-<time>.dump unless --no-safety-dump is given.
Stop the daemon first so it does not write in between.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			path, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			fi, err := os.Stat(path)
			if err != nil {
				return err
			}
			tool := backupTool(cfg)
			tg, err := tool.Target()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "restore %s (%d bytes, %s)\ninto    %s via container %s\n",
				path, fi.Size(), fi.ModTime().Format("2006-01-02 15:04"), tg, cfg.Backup.Container)
			fmt.Fprintln(out, "Everything the dump contains is dropped and recreated in that database.")
			switch a.hostOS() {
			case "darwin":
				if launchdLoaded(install.LabelServe) {
					fmt.Fprintf(out, "Note: the daemon (%s) is running and may write meanwhile; stop it first with\n"+
						"  launchctl bootout gui/%d/%s\n", install.LabelServe, os.Getuid(), install.LabelServe)
				}
			case "linux":
				if systemdActive(install.UnitServe) {
					fmt.Fprintf(out, "Note: the daemon (%s) is running and may write meanwhile; stop it first with\n"+
						"  systemctl --user stop %s\n", install.UnitServe, install.UnitServe)
				}
			}
			if !yes {
				if !install.Confirm(cmd.InOrStdin(), out) {
					fmt.Fprintln(out, "aborted: nothing changed")
					return nil
				}
			}
			if !noSafety {
				safety := filepath.Join(cfg.Backup.Dir, "lore-pre-restore-"+time.Now().Format("20060102-150405")+".dump")
				if err := tool.Dump(cmd.Context(), safety); err != nil {
					return fmt.Errorf("safety dump of the current database (skip with --no-safety-dump): %w", err)
				}
				fmt.Fprintf(out, "current database saved to %s\n", safety)
			}
			if err := tool.Restore(cmd.Context(), path); err != nil {
				return err
			}
			fmt.Fprintln(out, "restored; run `lore migrate` if the dump is older than this binary, then `lore doctor`")
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&noSafety, "no-safety-dump", false, "do not dump the current database before restoring")
	return cmd
}
