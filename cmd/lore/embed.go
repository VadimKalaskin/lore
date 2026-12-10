package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/store"
)

func newEmbedCmd(a *app) *cobra.Command {
	var all, retryFailed bool
	cmd := &cobra.Command{
		Use:   "embed",
		Short: "Embed pending nodes now (the daemon's worker does this in the background)",
		Long: `Embed every node with embedding_status=pending via Ollama and exit.
--retry-failed re-queues nodes Ollama rejected; --all re-embeds everything (after a model change).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			emb := newEmbedder(cfg)
			if emb == nil {
				return errors.New("ollama is not configured (ollama.url / ollama.model in the config)")
			}
			ctx := cmd.Context()
			pool, err := store.OpenPool(ctx, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer pool.Close()
			st := store.New(pool)
			out := cmd.OutOrStdout()
			var reset []string
			switch {
			case all:
				reset = []string{"done", "failed"}
			case retryFailed:
				reset = []string{"failed"}
			}
			if len(reset) > 0 {
				n, err := st.ResetEmbeddings(ctx, reset)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "re-queued %d nodes\n", n)
			}
			stats, err := embed.NewWorker(st, emb, nil).Drain(ctx, func(s embed.Stats) {
				fmt.Fprintf(cmd.ErrOrStderr(), "\rembedded %d, failed %d", s.Done, s.Failed)
			})
			fmt.Fprintln(cmd.ErrOrStderr())
			if err != nil {
				return fmt.Errorf("embedding stopped after %d nodes: %w", stats.Done, err)
			}
			counts, err := st.EmbeddingCounts(ctx)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "embedded %d nodes; now done=%d pending=%d failed=%d\n",
				stats.Done, counts["done"], counts["pending"], counts["failed"])
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "re-embed all nodes")
	cmd.Flags().BoolVar(&retryFailed, "retry-failed", false, "re-queue nodes whose embedding failed")
	return cmd
}
