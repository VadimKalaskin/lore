package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/projects"
)

func newProjectsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "projects", Short: "Manage project and component nodes"}
	cmd.AddCommand(newProjectsScanCmd(a), newProjectsListCmd(a))
	return cmd
}

func newProjectsScanCmd(a *app) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Find git repositories under the configured roots and upsert project/component nodes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			comps := map[string][]string{}
			for slug, p := range cfg.Projects {
				comps[slug] = p.Components
			}
			repos, err := projects.Discover(cmd.Context(), projects.Options{
				Roots: cfg.Roots, Exclude: cfg.Exclude, Components: comps,
			})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if dryRun {
				for _, r := range repos {
					fmt.Fprintf(out, "%s\t%s\t[%s]\t%s\n", r.Slug, strings.Join(r.Paths, ", "), strings.Join(r.Stack, ","), r.DefaultBranch)
					for _, c := range r.Components {
						fmt.Fprintf(out, "  └ %s [%s]\n", c.Path, strings.Join(c.Stack, ","))
					}
				}
				return nil
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			changes, err := svc.ApplyScan(cmd.Context(), repos)
			if err != nil {
				return err
			}
			counts := map[string]int{}
			for _, c := range changes {
				counts[string(c.Kind)+" "+c.Action]++
				if c.Action != "unchanged" {
					fmt.Fprintf(out, "%-9s %-9s %s\n", c.Action, c.Kind, c.Name)
				}
			}
			fmt.Fprintf(out, "%d repositories; projects: %d created, %d updated, %d unchanged; components: %d created, %d updated, %d unchanged\n",
				len(repos), counts["project created"], counts["project updated"], counts["project unchanged"],
				counts["component created"], counts["component updated"], counts["component unchanged"])
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "only print what was found")
	return cmd
}

func newProjectsListCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List registered projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			ps, err := svc.Store().Projects(cmd.Context())
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "SLUG\tSTACK\tBRANCH\tID\tPATHS")
			for _, p := range ps {
				var at domain.ProjectAttrs
				_ = json.Unmarshal(p.Attrs, &at)
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", at.Slug, strings.Join(at.Stack, ","), at.DefaultBranch, p.ID, strings.Join(at.Paths, ", "))
			}
			return w.Flush()
		},
	}
}
