package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/hooks"
	"github.com/VadimKalaskin/lore/internal/ingest/session"
	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Hooks never fail: Claude Code must start normally whatever happens here.
// Problems are logged to <log_dir>/hooks.log on a best-effort basis.
func newHookCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "hook", Short: "Claude Code hook entry points (always exit 0)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "session-start",
		Short: "SessionStart hook: print must-conventions, active plans and breaking changes for the cwd",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			start := time.Now()
			cfg, err := a.loadConfig()
			if err != nil {
				cfg = config.Default()
			}
			err = hooks.SessionStart(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), "http://"+cfg.Listen, hooks.SessionStartTimeout)
			logHook(cfg, "session-start", start, err)
			return nil
		},
	}, &cobra.Command{
		Use:   "session-end",
		Short: "SessionEnd hook: queue the transcript for extraction and exit (< 200 ms)",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			start := time.Now()
			cfg, err := a.loadConfig()
			if err != nil {
				cfg = config.Default()
			}
			logHook(cfg, "session-end", start, hooks.SessionEnd(cmd.Context(), cmd.InOrStdin(), enqueueSession(cfg)))
			return nil
		},
	})
	return cmd
}

// enqueueSession inserts the extract_session job straight into PostgreSQL
// (the daemon may be down); if that does not succeed within the hook budget
// the job is spooled to a file that the worker picks up later.
func enqueueSession(cfg config.Config) hooks.Enqueuer {
	return func(ctx context.Context, in hooks.Input) error {
		job := session.Job{TranscriptPath: in.TranscriptPath, CWD: in.CWD, SessionID: in.SessionID}
		dbCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
		defer cancel()
		pool, err := store.OpenPool(dbCtx, cfg.DatabaseURL)
		if err == nil {
			defer pool.Close()
			if _, err = queue.Enqueue(dbCtx, store.New(pool), queue.TypeExtractSession, job); err == nil {
				return nil
			}
		}
		dir, derr := session.SpoolDir()
		if derr != nil {
			return errors.Join(err, derr)
		}
		if serr := session.WriteSpool(dir, job); serr != nil {
			return errors.Join(err, serr)
		}
		return fmt.Errorf("queued to spool %s: %w", dir, err)
	}
}

func logHook(cfg config.Config, name string, start time.Time, err error) {
	if err == nil {
		return
	}
	log, closeLog, lerr := openLog(cfg.LogDir, "hooks.log", nopWriter{})
	if lerr != nil {
		return
	}
	defer closeLog()
	log.Warn("hook failed", "hook", name, "ms", time.Since(start).Milliseconds(), "err", err.Error())
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
