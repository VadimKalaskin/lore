package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// openService connects to PostgreSQL and returns the service with a closer.
func (a *app) openService(ctx context.Context) (*service.Service, func(), error) {
	if a.svc != nil {
		// Tests inject a service over a throwaway database.
		return a.svc, func() {}, nil
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, nil, err
	}
	pool, err := store.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, err
	}
	return service.New(store.New(pool), service.WithEmbedder(newEmbedder(cfg))), pool.Close, nil
}

// newEmbedder returns the Ollama client from the config, or nil (full-text
// search only) when ollama.url is empty.
func newEmbedder(cfg config.Config) embed.Embedder {
	if cfg.Ollama.URL == "" || cfg.Ollama.Model == "" {
		return nil
	}
	return embed.NewOllama(cfg.Ollama.URL, cfg.Ollama.Model)
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// writeFlags are shared by remember and supersede.
type writeFlags struct {
	kind, title, summary, body, bodyFile, project, attrs string
	tags, links                                          []string
	force                                                bool
	updateOf                                             string
}

func (f *writeFlags) register(cmd *cobra.Command, withDedup bool) {
	cmd.Flags().StringVar(&f.kind, "kind", "", "node kind: decision, convention, plan, commitment, change, note, term, component")
	cmd.Flags().StringVar(&f.title, "title", "", "title (for conventions: the rule, imperative mood)")
	cmd.Flags().StringVar(&f.summary, "summary", "", "one-line summary, ≤ 120 chars (default: first sentence of the body)")
	cmd.Flags().StringVar(&f.body, "body", "", "markdown body")
	cmd.Flags().StringVar(&f.bodyFile, "body-file", "", "read the body from a file (- for stdin)")
	cmd.Flags().StringVar(&f.project, "project", "", "project slug or absolute path (empty = global)")
	cmd.Flags().StringVar(&f.attrs, "attrs", "", `attributes as JSON, e.g. '{"category":"testing","enforcement":"must"}'`)
	cmd.Flags().StringSliceVar(&f.tags, "tag", nil, "tag (repeatable)")
	cmd.Flags().StringArrayVar(&f.links, "link", nil, "outgoing edge TYPE:ID, e.g. affects:<project-id> (repeatable)")
	if withDedup {
		cmd.Flags().BoolVar(&f.force, "force", false, "create even if duplicate candidates exist")
		cmd.Flags().StringVar(&f.updateOf, "update-of", "", "update this existing node instead of creating one")
	}
}

func (f *writeFlags) input() (service.WriteInput, error) {
	in := service.WriteInput{
		Kind: f.kind, Title: f.title, Summary: f.summary, Body: f.body, Project: f.project, Tags: f.tags,
		Force: f.force, UpdateOf: f.updateOf,
	}
	if f.bodyFile != "" {
		var raw []byte
		var err error
		if f.bodyFile == "-" {
			raw, err = io.ReadAll(os.Stdin)
		} else {
			raw, err = os.ReadFile(f.bodyFile)
		}
		if err != nil {
			return in, fmt.Errorf("read body: %w", err)
		}
		in.Body = string(raw)
	}
	if f.attrs != "" {
		if !json.Valid([]byte(f.attrs)) {
			return in, fmt.Errorf("--attrs is not valid JSON")
		}
		in.Attrs = json.RawMessage(f.attrs)
	}
	for _, l := range f.links {
		t, id, ok := strings.Cut(l, ":")
		if !ok {
			return in, fmt.Errorf("--link %q: want TYPE:ID", l)
		}
		in.Links = append(in.Links, service.LinkInput{Type: t, ToID: id})
	}
	return in, nil
}

func newRememberCmd(a *app) *cobra.Command {
	var f writeFlags
	cmd := &cobra.Command{
		Use:   "remember",
		Short: "Store a node as active right away (same as MCP lore_remember)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := f.input()
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := svc.Remember(cmd.Context(), in, service.ActorUser)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), res)
		},
	}
	f.register(cmd, true)
	return cmd
}

func newSearchCmd(a *app) *cobra.Command {
	var in service.SearchInput
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "search QUERY",
		Short: "Search knowledge (same as MCP lore_search)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Query = strings.Join(args, " ")
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := svc.Search(cmd.Context(), in)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "SCORE\tKIND\tSTATUS\tPROJECT\tID\tTITLE")
			for _, h := range res.Hits {
				proj := "-"
				if h.Project != nil {
					proj = *h.Project
				}
				fmt.Fprintf(w, "%.4f\t%s\t%s\t%s\t%s\t%s\n", h.Score, h.Kind, h.Status, proj, h.ID, h.Title)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if res.Degraded {
				fmt.Fprintln(cmd.ErrOrStderr(), "(degraded: full-text only)")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&in.Project, "project", "", "project slug or path (boosts its nodes)")
	cmd.Flags().StringSliceVar(&in.Kinds, "kind", nil, "filter by kind (repeatable)")
	cmd.Flags().BoolVar(&in.IncludeInactive, "include-inactive", false, "include superseded and archived nodes")
	cmd.Flags().IntVar(&in.Limit, "limit", 10, "max results")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newGetCmd(a *app) *cobra.Command {
	var noEdges, history bool
	cmd := &cobra.Command{
		Use:   "get ID",
		Short: "Show a node with edges and optional history (same as MCP lore_get)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return fmt.Errorf("id %q is not a UUID", args[0])
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			v, err := svc.Get(cmd.Context(), id, !noEdges, history)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), v)
		},
	}
	cmd.Flags().BoolVar(&noEdges, "no-edges", false, "omit edges")
	cmd.Flags().BoolVar(&history, "history", false, "include version history")
	return cmd
}

func newUpdateCmd(a *app) *cobra.Command {
	var patch, reason, title, body, status string
	cmd := &cobra.Command{
		Use:   "update ID",
		Short: "Patch a node and record a new version (same as MCP lore_update)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return fmt.Errorf("id %q is not a UUID", args[0])
			}
			p := service.Patch{}
			if patch != "" {
				if p, err = service.DecodePatch(json.RawMessage(patch)); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("title") {
				p.Title = &title
			}
			if cmd.Flags().Changed("body") {
				p.Body = &body
			}
			if cmd.Flags().Changed("status") {
				p.Status = &status
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := svc.Update(cmd.Context(), id, p, reason, service.ActorUser)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), map[string]any{"id": n.ID, "version": n.Version, "status": n.Status})
		},
	}
	cmd.Flags().StringVar(&patch, "patch", "", `patch JSON: {"title","body","tags","attrs","status"}`)
	cmd.Flags().StringVar(&title, "title", "", "new title")
	cmd.Flags().StringVar(&body, "body", "", "new body")
	cmd.Flags().StringVar(&status, "status", "", "active or archived")
	cmd.Flags().StringVar(&reason, "reason", "", "why (required)")
	return cmd
}

func newSupersedeCmd(a *app) *cobra.Command {
	var f writeFlags
	var reason string
	cmd := &cobra.Command{
		Use:   "supersede OLD_ID",
		Short: "Replace an active node with a new one (same as MCP lore_supersede)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return fmt.Errorf("id %q is not a UUID", args[0])
			}
			in, err := f.input()
			if err != nil {
				return err
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			n, err := svc.Supersede(cmd.Context(), id, in, reason, service.ActorUser)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), map[string]any{"new_id": n.ID})
		},
	}
	f.register(cmd, false)
	cmd.Flags().StringVar(&reason, "reason", "", "why the old node is replaced (required)")
	return cmd
}

func newContextCmd(a *app) *cobra.Command {
	var in service.ContextInput
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "context",
		Short: "Print the context bundle for a project (same as MCP lore_context)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if in.Project == "" {
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				in.Project = wd
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := svc.Context(cmd.Context(), in)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			_, err = io.WriteString(cmd.OutOrStdout(), res.Markdown)
			return err
		},
	}
	cmd.Flags().StringVar(&in.Project, "project", "", "project slug or path (default: current directory)")
	cmd.Flags().StringVar(&in.Task, "task", "", "what you are about to do (selects relevant decisions)")
	cmd.Flags().StringSliceVar(&in.Paths, "path", nil, "file paths the task touches (repeatable)")
	cmd.Flags().IntVar(&in.MaxTokens, "max-tokens", service.DefaultContextTokens, "token budget")
	cmd.Flags().StringVar(&in.Detail, "detail", "auto", "auto, l0 (one line per item) or l1 (key fields for every item)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newConventionsCmd(a *app) *cobra.Command {
	var project, category, path string
	cmd := &cobra.Command{
		Use:   "conventions",
		Short: "List resolved conventions for a project (same as MCP lore_conventions)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if project == "" {
				wd, err := os.Getwd()
				if err != nil {
					return err
				}
				project = wd
			}
			svc, closeFn, err := a.openService(cmd.Context())
			if err != nil {
				return err
			}
			defer closeFn()
			res, err := svc.Conventions(cmd.Context(), project, category, path)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), res)
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project slug or path (default: current directory)")
	cmd.Flags().StringVar(&category, "category", "", "filter by category")
	cmd.Flags().StringVar(&path, "path", "", "file path for applies_to_paths matching")
	return cmd
}
