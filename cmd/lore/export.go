package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/export"
	"github.com/VadimKalaskin/lore/internal/store"
)

func newExportCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "export", Short: "Export the knowledge base"}
	var out string
	var withCommits bool
	md := &cobra.Command{
		Use:   "md --out DIR",
		Short: "Write active nodes as an Obsidian-compatible markdown vault (one file per node, [[wiki-links]])",
		Long: `Writes one markdown file per active node into DIR/<project>/<kind>/ (global nodes go to
DIR/_global/), with YAML frontmatter (id, kind, status, project, tags, attrs, …) and the
node's edges as [[wiki-links]]. Commits are skipped unless --with-commits.

The output is deterministic, so DIR can be a git repository. A re-export rewrites only
changed files and deletes files of nodes that are gone, but only files it wrote itself
(frontmatter line "` + export.Marker + `"); other files and hidden directories are left alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if out == "" {
				return errors.New("--out is required")
			}
			dir, err := config.ExpandHome(out)
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			pool, err := store.OpenPool(cmd.Context(), cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer pool.Close()
			v, err := export.Load(cmd.Context(), store.New(pool), withCommits)
			if err != nil {
				return err
			}
			files, err := export.Render(v)
			if err != nil {
				return err
			}
			st, err := export.Write(dir, files)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %d notes, %d written, %d unchanged, %d deleted\n",
				dir, len(files), st.Written, st.Unchanged, st.Deleted)
			return nil
		},
	}
	md.Flags().StringVar(&out, "out", "", "vault directory (created if missing)")
	md.Flags().BoolVar(&withCommits, "with-commits", false, "also export commit nodes")
	cmd.AddCommand(md)
	return cmd
}
