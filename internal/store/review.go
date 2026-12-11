package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// Suggestion is a stored LLM reviewer verdict for one draft (ADR-0009).
type Suggestion struct {
	DraftID       uuid.UUID
	Verdict       string
	Confidence    float32
	Reason        string
	Patch         json.RawMessage // nil = none
	MergeInto     *uuid.UUID
	RescopeTo     *string
	Model         string
	PromptVersion string
	CreatedAt     time.Time
	AppliedAt     *time.Time
	AppliedBy     *string
	DismissedAt   *time.Time
}

func toSuggestion(r dbq.ReviewSuggestion) Suggestion {
	s := Suggestion{
		DraftID: r.DraftID, Verdict: r.Verdict, Confidence: r.Confidence, Reason: r.Reason, MergeInto: r.MergeInto,
		RescopeTo: r.RescopeTo, Model: r.Model, PromptVersion: r.PromptVersion, CreatedAt: r.CreatedAt,
		AppliedAt: r.AppliedAt, AppliedBy: r.AppliedBy, DismissedAt: r.DismissedAt,
	}
	if len(r.Patch) > 0 {
		s.Patch = json.RawMessage(r.Patch)
	}
	return s
}

// noSuggestionTable reports whether err says review_suggestions does not
// exist yet (a database before migration 00005): reads then see no
// suggestions instead of failing, so older databases stay readable.
func noSuggestionTable(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "42P01"
}

// SaveSuggestion stores (or replaces) the suggestion of a draft.
func (s *Store) SaveSuggestion(ctx context.Context, sg Suggestion) error {
	var patch []byte
	if len(sg.Patch) > 0 && string(sg.Patch) != "null" {
		patch = sg.Patch
	}
	err := s.q.UpsertSuggestion(ctx, dbq.UpsertSuggestionParams{
		DraftID: sg.DraftID, Verdict: sg.Verdict, Confidence: sg.Confidence, Reason: sg.Reason, Patch: patch,
		MergeInto: sg.MergeInto, RescopeTo: sg.RescopeTo, Model: sg.Model, PromptVersion: sg.PromptVersion,
	})
	return mapErr("save suggestion", err)
}

// Suggestion returns the suggestion of a draft.
func (s *Store) Suggestion(ctx context.Context, draftID uuid.UUID) (Suggestion, error) {
	r, err := s.q.GetSuggestion(ctx, draftID)
	if err != nil {
		if noSuggestionTable(err) {
			return Suggestion{}, mapErr("get suggestion", ErrNotFound)
		}
		return Suggestion{}, mapErr("get suggestion", err)
	}
	return toSuggestion(r), nil
}

// Suggestions returns the suggestions of the given drafts by draft id.
func (s *Store) Suggestions(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Suggestion, error) {
	out := map[uuid.UUID]Suggestion{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListSuggestions(ctx, ids)
	if err != nil {
		if noSuggestionTable(err) {
			return out, nil
		}
		return nil, mapErr("list suggestions", err)
	}
	for _, r := range rows {
		out[r.DraftID] = toSuggestion(r)
	}
	return out, nil
}

// MarkSuggestionApplied records who applied a suggestion and when.
func (s *Store) MarkSuggestionApplied(ctx context.Context, draftID uuid.UUID, by string) error {
	return mapErr("mark suggestion applied", s.q.MarkSuggestionApplied(ctx, dbq.MarkSuggestionAppliedParams{DraftID: draftID, AppliedBy: &by}))
}

// DismissSuggestion hides a suggestion; it reports whether one was dismissed.
func (s *Store) DismissSuggestion(ctx context.Context, draftID uuid.UUID) (bool, error) {
	n, err := s.q.DismissSuggestion(ctx, draftID)
	if err != nil {
		return false, mapErr("dismiss suggestion", err)
	}
	return n > 0, nil
}

// DraftsWithoutSuggestion returns drafts the reviewer has not judged, oldest first.
func (s *Store) DraftsWithoutSuggestion(ctx context.Context, limit int) ([]domain.Node, error) {
	rows, err := s.q.DraftsWithoutSuggestion(ctx, int32(limit))
	if err != nil {
		return nil, mapErr("drafts without suggestion", err)
	}
	return toNodes(rows), nil
}

// PendingSuggestions returns suggestions of open drafts that were neither
// applied nor dismissed, oldest first.
func (s *Store) PendingSuggestions(ctx context.Context, limit int) ([]Suggestion, error) {
	rows, err := s.q.PendingAutoSuggestions(ctx, int32(limit))
	if err != nil {
		return nil, mapErr("pending suggestions", err)
	}
	out := make([]Suggestion, len(rows))
	for i, r := range rows {
		out[i] = toSuggestion(r)
	}
	return out, nil
}

// AppliedSuggestion is an applied suggestion with its draft's current state.
type AppliedSuggestion struct {
	Suggestion
	Title     string
	Kind      domain.Kind
	Status    domain.Status
	ProjectID *uuid.UUID
}

// AppliedSuggestions lists suggestions applied by actors starting with
// prefix, newest first.
func (s *Store) AppliedSuggestions(ctx context.Context, prefix string, limit int) ([]AppliedSuggestion, error) {
	rows, err := s.q.AppliedSuggestions(ctx, dbq.AppliedSuggestionsParams{ByPrefix: prefix, Lim: int32(limit)})
	if err != nil {
		if noSuggestionTable(err) {
			return nil, nil
		}
		return nil, mapErr("applied suggestions", err)
	}
	out := make([]AppliedSuggestion, len(rows))
	for i, r := range rows {
		out[i] = AppliedSuggestion{
			Suggestion: toSuggestion(dbq.ReviewSuggestion{
				DraftID: r.DraftID, Verdict: r.Verdict, Confidence: r.Confidence, Reason: r.Reason, Patch: r.Patch,
				MergeInto: r.MergeInto, RescopeTo: r.RescopeTo, Model: r.Model, PromptVersion: r.PromptVersion,
				CreatedAt: r.CreatedAt, AppliedAt: r.AppliedAt, AppliedBy: r.AppliedBy, DismissedAt: r.DismissedAt,
			}),
			Title: r.Title, Kind: domain.Kind(r.Kind), Status: domain.Status(r.Status), ProjectID: r.ProjectID,
		}
	}
	return out, nil
}

// SuggestionCounts counts open suggestions of open drafts by verdict.
func (s *Store) SuggestionCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.q.CountSuggestions(ctx)
	if err != nil {
		if noSuggestionTable(err) {
			return map[string]int{}, nil
		}
		return nil, mapErr("count suggestions", err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.Verdict] = int(r.N)
	}
	return out, nil
}

// DraftDecision is one "review: ..." version of a node that was proposed as
// a draft, with the draft as proposed (version 1).
type DraftDecision struct {
	ID        uuid.UUID
	Status    domain.Status // current status
	Proposed  domain.Node
	Version   int
	Reason    string
	ChangedBy string
	DecidedAt time.Time
}

// DraftDecisions lists review decisions of drafts created since since,
// grouped by node and ordered by version. It only reads nodes and versions.
func (s *Store) DraftDecisions(ctx context.Context, since time.Time) ([]DraftDecision, error) {
	rows, err := s.q.ClosedDraftDecisions(ctx, since)
	if err != nil {
		return nil, mapErr("draft decisions", err)
	}
	out := make([]DraftDecision, 0, len(rows))
	var last uuid.UUID
	var proposed domain.Node
	for _, r := range rows {
		if r.ID != last {
			proposed = domain.Node{}
			if err := json.Unmarshal(r.Proposed, &proposed); err != nil {
				continue
			}
			last = r.ID
		}
		out = append(out, DraftDecision{
			ID: r.ID, Status: domain.Status(r.Status), Proposed: proposed, Version: int(r.Version),
			Reason: r.Reason, ChangedBy: r.ChangedBy, DecidedAt: r.DecidedAt,
		})
	}
	return out, nil
}

// DeleteEdgesCreatedSince removes edges of one type from a node to any of
// toIDs created by by at or after since (undo of a merge).
func (s *Store) DeleteEdgesCreatedSince(ctx context.Context, from uuid.UUID, t domain.EdgeType, by string, since time.Time, toIDs []uuid.UUID) (int64, error) {
	n, err := s.q.DeleteEdgesCreatedSince(ctx, dbq.DeleteEdgesCreatedSinceParams{
		FromID: from, Type: string(t), CreatedBy: by, Since: since, ToIds: toIDs,
	})
	return n, mapErr("delete edges", err)
}
