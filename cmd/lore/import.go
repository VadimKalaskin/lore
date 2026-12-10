package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/ingest"
	"github.com/VadimKalaskin/lore/internal/ingest/claudemem"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
)

func newImportCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "import", Short: "Import documents into the knowledge base"}
	var project string
	var noExtract bool
	run := func(cmd *cobra.Command, label string, fn func(*service.Service, ingest.ImportOptions) (ingest.ImportStats, error)) error {
		cfg, err := a.loadConfig()
		if err != nil {
			return err
		}
		svc, closeFn, err := a.openService(cmd.Context())
		if err != nil {
			return err
		}
		defer closeFn()
		out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
		opts := ingest.ImportOptions{
			Project: project, Exclude: cfg.Exclude, Denylist: cfg.SecretsDenylist,
			Extract: !noExtract && cfg.Extractor.Type != "noop",
			Report:  func(r service.ImportResult) { reportImport(out, errOut, r) },
		}
		st, err := fn(svc, opts)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %d created, %d updated, %d unchanged, %d skipped; %d queued for extraction\n",
			label, st.Created, st.Updated, st.Unchanged, st.Skipped, st.Queued)
		return nil
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "docs",
		Short: "Import CLAUDE.md, AGENTS.md and docs/**/*.md (ADRs) of registered projects; queue extraction of changed files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd, "docs", func(svc *service.Service, o ingest.ImportOptions) (ingest.ImportStats, error) {
				return ingest.ImportDocs(cmd.Context(), svc, redact.New(), o)
			})
		},
	}, &cobra.Command{
		Use:   "claude-memory",
		Short: "Import Claude Code memory files (~/.claude/projects/*/memory/*.md, read-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			return run(cmd, "claude-memory", func(svc *service.Service, o ingest.ImportOptions) (ingest.ImportStats, error) {
				return ingest.ImportClaudeMemory(cmd.Context(), svc, redact.New(), filepath.Join(home, ".claude"), o)
			})
		},
	}, &cobra.Command{
		Use:   "claude-mem",
		Short: "Optional claude-mem import: reports whether a local observation store exists",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st := claudemem.Probe("")
			fmt.Fprintf(cmd.OutOrStdout(), "claude-mem: %s (data dir %s, %d database files); nothing imported\n",
				st.Note, st.DataDir, len(st.Databases))
			return nil
		},
	})
	cmd.PersistentFlags().StringVar(&project, "project", "", "only this project slug")
	cmd.PersistentFlags().BoolVar(&noExtract, "no-extract", false, "store sources only, do not queue LLM extraction")
	return cmd
}

func reportImport(out, errOut io.Writer, r service.ImportResult) {
	if r.Action == "error" {
		fmt.Fprintf(errOut, "skip %s: %s\n", r.Path, r.Reason)
		return
	}
	line := fmt.Sprintf("%-9s %s", r.Action, r.Path)
	if r.Reason != "" {
		line += " (" + r.Reason + ")"
	}
	if r.Redactions > 0 {
		line += fmt.Sprintf(" [%d redacted]", r.Redactions)
	}
	fmt.Fprintln(out, line)
}
