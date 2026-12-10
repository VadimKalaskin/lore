// Package ingest wires sources (documents, Claude Code memory, sessions) to
// the extractor and the review queue. Subpackages find and parse sources;
// this package owns the extraction jobs and their daily budget.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Extraction runs the extractor for queued sources under a shared daily
// budget of extractor calls (config extractor.daily_limit).
type Extraction struct {
	Svc        *service.Service
	Extractor  extract.Extractor
	DailyLimit int // <= 0 = unlimited
	Log        *slog.Logger
	Now        func() time.Time
}

func (e *Extraction) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Extraction) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Reserve takes one extractor call from today's budget, or returns a
// *queue.DeferError until midnight when the budget is spent. The noop
// extractor is free.
func (e *Extraction) Reserve(ctx context.Context) error {
	if e.DailyLimit <= 0 || e.Extractor.Name() == "noop" {
		return nil
	}
	now := e.now()
	n, err := e.Svc.Store().IncrementCounter(ctx, "extract:count:"+now.Format(time.DateOnly))
	if err != nil {
		return err
	}
	if n > e.DailyLimit {
		return &queue.DeferError{Until: queue.NextMidnight(now), Reason: fmt.Sprintf("daily_limit %d reached", e.DailyLimit)}
	}
	return nil
}

// DocJob is the payload of an import_doc job.
type DocJob struct {
	SourceID uuid.UUID `json:"source_id"`
}

// QueueSource enqueues extraction of a stored source unless its current
// hash was already extracted or a job for it is pending. It reports whether
// a job was added. Re-importing an unchanged file therefore adds nothing.
func QueueSource(ctx context.Context, st *store.Store, source domain.Node) (bool, error) {
	var a domain.SourceAttrs
	if err := json.Unmarshal(source.Attrs, &a); err != nil {
		return false, fmt.Errorf("source attrs: %w", err)
	}
	done, err := st.Cursor(ctx, service.ExtractCursor(a.URI))
	if err != nil || done == a.ContentHash {
		return false, err
	}
	payload, _ := json.Marshal(DocJob{SourceID: source.ID})
	if n, err := st.PendingJobs(ctx, queue.TypeImportDoc, payload); err != nil || n > 0 {
		return false, err
	}
	_, err = st.EnqueueJob(ctx, queue.TypeImportDoc, payload, time.Time{})
	return err == nil, err
}

// HandleDoc is the import_doc job handler: it extracts drafts from a
// stored (already redacted) source body.
func (e *Extraction) HandleDoc(ctx context.Context, j store.Job) error {
	var p DocJob
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return queue.Permanent(fmt.Errorf("decode payload: %w", err))
	}
	st := e.Svc.Store()
	src, err := st.GetNode(ctx, p.SourceID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // purged meanwhile
	}
	if err != nil {
		return err
	}
	var a domain.SourceAttrs
	_ = json.Unmarshal(src.Attrs, &a)
	cursor := service.ExtractCursor(a.URI)
	if done, err := st.Cursor(ctx, cursor); err != nil || done == a.ContentHash {
		return err
	}
	if err := e.Reserve(ctx); err != nil {
		return err
	}
	slug := e.Svc.ProjectRefOf(ctx, src)
	drafts, err := e.Extractor.Extract(ctx, extract.Input{SourceType: extract.SourceFile, URI: a.URI, Project: slug, Text: src.Body})
	if err != nil {
		return err
	}
	res, err := e.Svc.ProposeDrafts(ctx, src, e.proposeScope(ctx, src, a.URI, slug), drafts, service.Actor("ingest:docs"))
	if err != nil {
		return err
	}
	e.log().Info("extracted source", "uri", a.URI, "drafts", res.Created, "updates", res.Updates, "repeated", res.Repeated, "invalid", res.Invalid)
	return st.SetCursor(ctx, cursor, a.ContentHash)
}

// proposeScope picks the write scope of drafts from a source: the file path
// (so component and path-level scope resolve) when it lies inside the
// source's project, otherwise the project slug ("" = global), e.g. for
// Claude Code memory files that live under ~/.claude.
func (e *Extraction) proposeScope(ctx context.Context, src domain.Node, uri, slug string) string {
	path, ok := strings.CutPrefix(uri, "file://")
	if !ok || src.ProjectID == nil {
		return slug
	}
	sc, err := e.Svc.ResolveScope(ctx, path)
	if err == nil && sc.Project != nil && sc.Project.ID == *src.ProjectID {
		return path
	}
	return slug
}
