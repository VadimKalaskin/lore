package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/demo"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/service"
)

func newDemoCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Fictional demo knowledge graph (company Acme) for trying lore out",
		Long: `Seeds or removes a fictional knowledge graph of the company Acme: projects acme-api
(components services/auth, services/billing), acme-web and acme-mobile with conventions,
decisions (one superseded), changes, plans, commitments, notes, terms and drafts in the
review queue. Every demo node is tagged "demo". eval/queries.yaml is written against it.`,
	}
	cmd.AddCommand(newDemoSeedCmd(a), newDemoResetCmd(a))
	return cmd
}

func newDemoSeedCmd(a *app) *cobra.Command {
	var force bool
	var root string
	cmd := &cobra.Command{
		Use:   "seed",
		Short: "Fill an empty (or dedicated) database with the Acme demo dataset",
		Long: `Writes the demo dataset through the same validation as agent writes. Projects are
registered under --root (default /demo: /demo/acme-api, ...); the directories need not exist.

Refuses when the database holds non-demo nodes or demo data is already seeded, unless
--force: then the demo is added next to your nodes, and earlier demo nodes are replaced.
With Ollama configured, the new nodes are embedded right away.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			rep, err := demo.Seed(cmd.Context(), svc, demo.Options{Root: root, Force: force})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if rep.Replaced > 0 {
				fmt.Fprintf(out, "replaced %d earlier demo nodes\n", rep.Replaced)
			}
			fmt.Fprintf(out, "seeded %d demo nodes (%s), %d drafts in the review queue; projects under %s\n",
				rep.Total(), kindCounts(rep.Created), rep.Drafts, rep.Root)
			if a.svc == nil {
				return embedNow(cmd, a, svc)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "seed even if the database holds other nodes; replace earlier demo data")
	cmd.Flags().StringVar(&root, "root", demo.DefaultRoot, "absolute directory the demo projects are registered under")
	return cmd
}

// embedNow embeds pending nodes when Ollama is configured, so that hybrid
// search works without waiting for the daemon's worker.
func embedNow(cmd *cobra.Command, a *app, svc *service.Service) error {
	cfg, err := a.loadConfig()
	if err != nil {
		return err
	}
	emb := newEmbedder(cfg)
	out := cmd.OutOrStdout()
	if emb == nil {
		fmt.Fprintln(out, "ollama is not configured: search stays full-text only")
		return nil
	}
	stats, err := embed.NewWorker(svc.Store(), emb, nil).Drain(cmd.Context(), nil)
	if err != nil {
		fmt.Fprintf(out, "embedding stopped after %d nodes (%v); the daemon or `lore embed` will finish it\n", stats.Done, err)
		return nil
	}
	fmt.Fprintf(out, "embedded %d nodes\n", stats.Done)
	return nil
}

func newDemoResetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "reset",
		Short: "Delete every demo-tagged node (with its versions and edges); other nodes are untouched",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			return demoReset(cmd.Context(), cmd, svc)
		},
	}
}

func demoReset(ctx context.Context, cmd *cobra.Command, svc *service.Service) error {
	rep, err := demo.Reset(ctx, svc.Store())
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "deleted %d demo nodes\n", rep.Deleted)
	if len(rep.Kept) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "kept %s: non-demo nodes belong to them\n", strings.Join(rep.Kept, ", "))
	}
	return nil
}

func kindCounts(m map[domain.Kind]int) string {
	var parts []string
	for _, k := range domain.Kinds {
		if n := m[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return strings.Join(parts, ", ")
}
