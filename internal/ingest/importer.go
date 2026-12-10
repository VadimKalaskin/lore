package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/ingest/docs"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
)

// ImportOptions configure ImportDocs and ImportClaudeMemory.
type ImportOptions struct {
	Project  string   // only this project slug ("" = all)
	Exclude  []string // config exclude globs
	Denylist []string // config secrets_denylist
	// Extract queues an import_doc job for every source whose current
	// content was not extracted yet (false with the noop extractor).
	Extract bool
	// Report is called for every file that was not unchanged, and for
	// read errors (Action "error").
	Report func(service.ImportResult)
}

// ImportStats counts per-file outcomes.
type ImportStats struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Skipped   int `json:"skipped"`
	Queued    int `json:"queued"`
}

func (s *ImportStats) add(r service.ImportResult) {
	switch r.Action {
	case "created":
		s.Created++
	case "updated":
		s.Updated++
	case "unchanged":
		s.Unchanged++
	default:
		s.Skipped++
	}
}

func (o ImportOptions) report(r service.ImportResult) {
	if o.Report != nil && r.Action != "unchanged" {
		o.Report(r)
	}
}

// ImportDocs imports CLAUDE.md, AGENTS.md and docs/**/*.md (ADRs included)
// of every registered project as redacted source nodes and queues
// extraction of new or changed content. Unchanged files add nothing.
func ImportDocs(ctx context.Context, svc *service.Service, red *redact.Redactor, opts ImportOptions) (ImportStats, error) {
	var stats ImportStats
	ps, err := svc.Store().Projects(ctx)
	if err != nil {
		return stats, err
	}
	for _, p := range ps {
		var at domain.ProjectAttrs
		_ = json.Unmarshal(p.Attrs, &at)
		if opts.Project != "" && at.Slug != opts.Project {
			continue
		}
		for _, root := range at.Paths {
			files, err := docs.Find(ctx, root, docs.Options{Exclude: opts.Exclude, Denylist: opts.Denylist, DocsDirs: true})
			if err != nil {
				opts.report(service.ImportResult{Path: root, Action: "error", Reason: err.Error()})
				continue
			}
			for _, f := range files {
				if err := importOne(ctx, svc, red, service.DocInput{Path: f}, opts, &stats); err != nil {
					return stats, err
				}
			}
		}
	}
	return stats, nil
}

// ImportClaudeMemory imports Claude Code memory files from claudeDir
// (~/.claude/projects/*/memory/*.md, read-only), scoped to the project
// whose path matches the encoded directory name, or global.
func ImportClaudeMemory(ctx context.Context, svc *service.Service, red *redact.Redactor, claudeDir string, opts ImportOptions) (ImportStats, error) {
	var stats ImportStats
	files, err := docs.FindClaudeMemory(claudeDir, opts.Denylist)
	if err != nil {
		return stats, err
	}
	ps, err := svc.Store().Projects(ctx)
	if err != nil {
		return stats, err
	}
	paths := map[string][]string{}
	for _, p := range ps {
		var at domain.ProjectAttrs
		_ = json.Unmarshal(p.Attrs, &at)
		paths[at.Slug] = at.Paths
	}
	for _, f := range files {
		slug := docs.MatchProject(f.Dir, paths)
		if opts.Project != "" && slug != opts.Project {
			continue
		}
		in := service.DocInput{Path: f.Path, Project: slug, Actor: "ingest:claude-memory"}
		if err := importOne(ctx, svc, red, in, opts, &stats); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func importOne(ctx context.Context, svc *service.Service, red *redact.Redactor, in service.DocInput, opts ImportOptions, stats *ImportStats) error {
	content, err := os.ReadFile(in.Path)
	if err != nil {
		opts.report(service.ImportResult{Path: in.Path, Action: "error", Reason: err.Error()})
		stats.Skipped++
		return nil
	}
	in.Content = content
	res, err := svc.ImportDocument(ctx, in, red)
	if err != nil {
		return fmt.Errorf("import %s: %w", in.Path, err)
	}
	stats.add(res)
	opts.report(res)
	if !opts.Extract || res.Action == "skipped" {
		return nil
	}
	src, err := svc.Store().GetNode(ctx, res.SourceID)
	if err != nil {
		return err
	}
	queued, err := QueueSource(ctx, svc.Store(), src)
	if err != nil {
		return err
	}
	if queued {
		stats.Queued++
	}
	return nil
}
