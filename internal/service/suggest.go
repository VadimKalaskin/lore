package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Reviewer verdicts (ADR-0009).
const (
	VerdictApprove    = "approve"
	VerdictReject     = "reject"
	VerdictMerge      = "merge"
	VerdictRescope    = "rescope"
	VerdictNeedsHuman = "needs_human"
)

// Verdicts lists every reviewer verdict.
var Verdicts = []string{VerdictApprove, VerdictReject, VerdictMerge, VerdictRescope, VerdictNeedsHuman}

// ScopeGlobal is the rescope target for "no project".
const ScopeGlobal = "global"

// ReviewerActorPrefix starts the actor of every automatic reviewer action
// ("reviewer:<model>"); AutoReasonPrefix starts its history reason.
const (
	ReviewerActorPrefix = "reviewer:"
	AutoReasonPrefix    = "auto-review: "
)

// ReviewerActor returns the actor of auto-review actions for model.
func ReviewerActor(model string) Actor {
	if model == "" {
		model = "default"
	}
	return Actor(ReviewerActorPrefix + model)
}

// Suggestion is the reviewer's verdict on a draft as the inbox shows it.
type Suggestion struct {
	Verdict       string          `json:"verdict"`
	Confidence    float64         `json:"confidence"`
	Reason        string          `json:"reason"`
	Patch         json.RawMessage `json:"patch,omitempty"`
	MergeInto     *uuid.UUID      `json:"merge_into"`
	MergeTitle    *string         `json:"merge_title,omitempty"`
	RescopeTo     *string         `json:"rescope_to"`
	Model         string          `json:"model"`
	PromptVersion string          `json:"prompt_version"`
	CreatedAt     time.Time       `json:"created_at"`
	AppliedAt     *time.Time      `json:"applied_at"`
	AppliedBy     *string         `json:"applied_by"`
}

func suggestionView(sg store.Suggestion) *Suggestion {
	return &Suggestion{
		Verdict: sg.Verdict, Confidence: roundConf(sg.Confidence), Reason: sg.Reason, Patch: sg.Patch,
		MergeInto: sg.MergeInto, RescopeTo: sg.RescopeTo, Model: sg.Model, PromptVersion: sg.PromptVersion,
		CreatedAt: sg.CreatedAt.UTC(), AppliedAt: utcPtr(sg.AppliedAt), AppliedBy: sg.AppliedBy,
	}
}

func roundConf(c float32) float64 { return float64(int(float64(c)*1000+0.5)) / 1000 }

// NewSuggestion is a verdict to store for a draft.
type NewSuggestion struct {
	DraftID       uuid.UUID
	Verdict       string
	Confidence    float64
	Reason        string
	Patch         *Patch
	MergeInto     *uuid.UUID
	RescopeTo     *string
	Model         string
	PromptVersion string
}

// SaveSuggestion stores the reviewer's verdict for a draft (replacing an
// older one). It never changes the draft itself.
func (s *Service) SaveSuggestion(ctx context.Context, in NewSuggestion) error {
	if !isVerdict(in.Verdict) {
		return invalid("verdict %q is invalid; one of: %s", in.Verdict, strings.Join(Verdicts, ", "))
	}
	if in.Confidence < 0 || in.Confidence > 1 {
		return invalid("confidence %v is out of range 0..1", in.Confidence)
	}
	sg := store.Suggestion{
		DraftID: in.DraftID, Verdict: in.Verdict, Confidence: float32(in.Confidence), Reason: in.Reason,
		MergeInto: in.MergeInto, RescopeTo: in.RescopeTo, Model: in.Model, PromptVersion: in.PromptVersion,
	}
	if in.Patch != nil {
		raw, err := json.Marshal(in.Patch)
		if err != nil {
			return err
		}
		sg.Patch = raw
	}
	return s.st.SaveSuggestion(ctx, sg)
}

func isVerdict(v string) bool {
	for _, x := range Verdicts {
		if x == v {
			return true
		}
	}
	return false
}

// SuggestionOf returns the open (not dismissed) suggestion of a draft, or nil.
func (s *Service) SuggestionOf(ctx context.Context, draftID uuid.UUID) (*Suggestion, error) {
	sg, err := s.st.Suggestion(ctx, draftID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sg.DismissedAt != nil {
		return nil, nil
	}
	v := suggestionView(sg)
	s.mergeTitle(ctx, v)
	return v, nil
}

func (s *Service) mergeTitle(ctx context.Context, v *Suggestion) {
	if v == nil || v.MergeInto == nil {
		return
	}
	if n, err := s.st.GetNode(ctx, *v.MergeInto); err == nil {
		t := n.Title
		v.MergeTitle = &t
	}
}

// suggestionsFor returns the open suggestions of the given drafts.
func (s *Service) suggestionsFor(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]store.Suggestion, error) {
	all, err := s.st.Suggestions(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, sg := range all {
		if sg.DismissedAt != nil {
			delete(all, id)
		}
	}
	return all, nil
}

// DismissSuggestion hides the suggestion of a draft (the human disagrees).
func (s *Service) DismissSuggestion(ctx context.Context, draftID uuid.UUID) error {
	if _, err := s.draft(ctx, draftID); err != nil {
		return err
	}
	ok, err := s.st.DismissSuggestion(ctx, draftID)
	if err != nil {
		return err
	}
	if !ok {
		return tagged(invalid("draft %s has no open suggestion", draftID), ErrNotFound)
	}
	return nil
}

// ApplyOptions controls ApplySuggestion.
type ApplyOptions struct {
	By Actor
	// AllowApprove permits applying an approve verdict. Only a human may
	// approve (REST apply, CLI accept); the worker and `lore review auto`
	// never set it.
	AllowApprove bool
	// ReasonPrefix starts the history reason ("auto-review: ").
	ReasonPrefix string
}

// ApplyResult is the outcome of applying a suggestion.
type ApplyResult struct {
	DraftID uuid.UUID     `json:"draft_id"`
	Verdict string        `json:"verdict"`
	ID      uuid.UUID     `json:"id"`
	Status  domain.Status `json:"status"`
	Version int           `json:"version,omitempty"`
	Project *string       `json:"project,omitempty"`
}

// ApplySuggestion carries out the stored verdict through the regular review
// operations: approve (only with AllowApprove), reject, merge into the
// suggested node, or rescope (the draft stays a draft for a human to
// approve). needs_human has nothing to apply.
func (s *Service) ApplySuggestion(ctx context.Context, draftID uuid.UUID, opt ApplyOptions) (ApplyResult, error) {
	res := ApplyResult{DraftID: draftID}
	if _, err := s.draft(ctx, draftID); err != nil {
		return res, err
	}
	sg, err := s.st.Suggestion(ctx, draftID)
	if errors.Is(err, store.ErrNotFound) {
		return res, tagged(invalid("draft %s has no suggestion", draftID), ErrNotFound)
	}
	if err != nil {
		return res, err
	}
	if sg.DismissedAt != nil || sg.AppliedAt != nil {
		return res, tagged(invalid("the suggestion of draft %s was already dismissed or applied", draftID), ErrConflict)
	}
	res.Verdict = sg.Verdict
	reason := strings.TrimSpace(opt.ReasonPrefix + sg.Reason)
	if reason == "" {
		reason = "reviewer suggestion"
	}
	switch sg.Verdict {
	case VerdictApprove:
		if !opt.AllowApprove {
			return res, invalid("approve is never applied automatically; a human approves the draft")
		}
		var p *Patch
		if len(sg.Patch) > 0 {
			pp, err := DecodePatch(sg.Patch)
			if err != nil {
				return res, err
			}
			p = &pp
		}
		n, err := s.ApproveWithReason(ctx, draftID, p, "suggestion: "+reason, opt.By)
		if err != nil {
			return res, err
		}
		res.ID, res.Status, res.Version = n.ID, n.Status, n.Version
	case VerdictReject:
		if err := s.Reject(ctx, draftID, reason, opt.By); err != nil {
			return res, err
		}
		res.ID, res.Status = draftID, domain.StatusRejected
	case VerdictMerge:
		if sg.MergeInto == nil {
			return res, invalid("the merge suggestion of draft %s has no target", draftID)
		}
		n, err := s.MergeDraft(ctx, draftID, *sg.MergeInto, nil, reason, opt.By)
		if err != nil {
			return res, err
		}
		res.ID, res.Status, res.Version = n.ID, n.Status, n.Version
	case VerdictRescope:
		if sg.RescopeTo == nil {
			return res, invalid("the rescope suggestion of draft %s has no target scope", draftID)
		}
		n, err := s.Rescope(ctx, draftID, *sg.RescopeTo, reason, opt.By)
		if err != nil {
			return res, err
		}
		res.ID, res.Status, res.Version, res.Project = n.ID, n.Status, n.Version, s.slugPtr(ctx, n.ProjectID)
	default:
		return res, invalid("verdict %s has nothing to apply; review the draft yourself", sg.Verdict)
	}
	if err := s.st.MarkSuggestionApplied(ctx, draftID, string(opt.By)); err != nil {
		return res, err
	}
	return res, nil
}

// Rescope moves a draft to another project ("global" or "" = no project).
// The draft stays a draft: rescoping never approves.
func (s *Service) Rescope(ctx context.Context, draftID uuid.UUID, scope, reason string, by Actor) (domain.Node, error) {
	d, err := s.draft(ctx, draftID)
	if err != nil {
		return d, err
	}
	var to *uuid.UUID
	label := ScopeGlobal
	if sc := strings.TrimSpace(scope); sc != "" && sc != ScopeGlobal {
		p, err := s.st.ProjectBySlug(ctx, sc)
		if err != nil {
			return d, tagField(s.unknownSlug(ctx, sc), "rescope_to")
		}
		id := p.ID
		to, label = &id, sc
	}
	if sameScope(d.ProjectID, to) {
		return d, tagged(invalid("draft %s is already %s", draftID, label), ErrConflict)
	}
	n, err := s.st.UpdateNode(ctx, draftID, func(cur domain.Node) (domain.Node, error) {
		if cur.Status != domain.StatusDraft {
			return cur, tagged(invalid("node %s is no longer a draft", draftID), ErrConflict)
		}
		cur.ProjectID, cur.ComponentID = to, nil
		return cur, nil
	}, withReason("review: rescope to "+label, reason), string(by))
	return n, wrapStoreErr(err)
}

func sameScope(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// ReopenResult is the outcome of undoing a review action.
type ReopenResult struct {
	DraftID uuid.UUID     `json:"draft_id"`
	Status  domain.Status `json:"status"`
	Undone  string        `json:"undone"` // reject, merge or rescope
	Project *string       `json:"project,omitempty"`
}

// Reopen undoes a closing review action so the draft is back in the inbox:
// a rejected draft becomes a draft again; a merge is reverted on the target
// (body and tags restored, copied sources removed) when the target has not
// changed since; an auto-applied rescope is moved back. An applied update
// ("applied to") was approved by a human and cannot be reopened. The
// draft's suggestion is dismissed so auto mode does not repeat the action.
func (s *Service) Reopen(ctx context.Context, draftID uuid.UUID, reason string, by Actor) (ReopenResult, error) {
	res := ReopenResult{DraftID: draftID}
	n, err := s.st.GetNode(ctx, draftID)
	if err != nil {
		return res, wrapStoreErr(err)
	}
	hist, err := s.st.History(ctx, draftID)
	if err != nil {
		return res, err
	}
	if len(hist) == 0 {
		return res, tagged(invalid("node %s has no history", draftID), ErrNotFound)
	}
	var first domain.Node
	_ = json.Unmarshal(hist[0].Snapshot, &first)
	if first.Status != domain.StatusDraft {
		return res, tagged(invalid("node %s was not proposed as a draft", draftID), ErrConflict)
	}
	last := hist[len(hist)-1]
	switch {
	case n.Status == domain.StatusDraft:
		return s.undoRescope(ctx, n, hist, reason, by)
	case n.Status != domain.StatusRejected:
		return res, tagged(invalid("node %s is %s; only rejected or merged drafts can be reopened", draftID, n.Status), ErrConflict)
	case strings.HasPrefix(last.Reason, "review: applied to"):
		return res, tagged(invalid("draft %s was applied as an approved update; edit the target instead", draftID), ErrConflict)
	case strings.HasPrefix(last.Reason, "review: merged into "):
		target, err := uuid.Parse(strings.Fields(strings.TrimPrefix(last.Reason, "review: merged into "))[0])
		if err != nil {
			return res, invalid("cannot read the merge target from %q", last.Reason)
		}
		if err := s.undoMerge(ctx, n, target, last, by); err != nil {
			return res, err
		}
		res.Undone = VerdictMerge
	default:
		res.Undone = VerdictReject
	}
	_, err = s.st.UpdateNode(ctx, draftID, func(cur domain.Node) (domain.Node, error) {
		if cur.Status != domain.StatusRejected {
			return cur, tagged(invalid("node %s is no longer rejected", draftID), ErrConflict)
		}
		cur.Status = domain.StatusDraft
		return cur, nil
	}, withReason("review: reopen", reason), string(by))
	if err != nil {
		return res, wrapStoreErr(err)
	}
	if _, err := s.st.DismissSuggestion(ctx, draftID); err != nil {
		return res, err
	}
	res.Status = domain.StatusDraft
	return res, nil
}

// undoMerge restores the merge target to its content before the merge of
// draft d, provided nothing changed it since.
func (s *Service) undoMerge(ctx context.Context, d domain.Node, target uuid.UUID, closed domain.Version, by Actor) error {
	hist, err := s.st.History(ctx, target)
	if err != nil {
		return wrapStoreErr(err)
	}
	mark := "review: merge draft " + d.ID.String()
	idx := -1
	for i, v := range hist {
		if strings.HasPrefix(v.Reason, mark) {
			idx = i
		}
	}
	if idx < 1 {
		return tagged(invalid("merge of draft %s is not in the history of %s", d.ID, target), ErrConflict)
	}
	if idx != len(hist)-1 {
		return tagged(invalid("merge target %s changed after the merge; reopen is refused to keep those edits (edit the target by hand)", target), ErrConflict)
	}
	var before domain.Node
	if err := json.Unmarshal(hist[idx-1].Snapshot, &before); err != nil {
		return fmt.Errorf("decode snapshot: %w", err)
	}
	mergedVersion := hist[idx].Version
	_, err = s.st.UpdateNode(ctx, target, func(cur domain.Node) (domain.Node, error) {
		if cur.Version != mergedVersion {
			return cur, tagged(invalid("merge target %s changed after the merge", target), ErrConflict)
		}
		cur.Title, cur.Summary, cur.Body, cur.Tags, cur.Attrs = before.Title, before.Summary, before.Body, before.Tags, before.Attrs
		return cur, nil
	}, "review: undo merge of draft "+d.ID.String(), string(by))
	if err != nil {
		return wrapStoreErr(err)
	}
	srcs, err := s.st.DerivedFrom(ctx, d.ID)
	if err != nil {
		return err
	}
	if len(srcs) > 0 {
		ids := make([]uuid.UUID, len(srcs))
		for i, src := range srcs {
			ids[i] = src.ID
		}
		// The merge copied these edges as the closing actor just before it
		// closed the draft; edges the target already had were kept as is.
		since := hist[idx].CreatedAt.Add(-time.Second)
		if _, err := s.st.DeleteEdgesCreatedSince(ctx, target, domain.EdgeDerivedFrom, closed.ChangedBy, since, ids); err != nil {
			return err
		}
	}
	return nil
}

// undoRescope moves an open draft back to the scope it had before an
// automatic rescope.
func (s *Service) undoRescope(ctx context.Context, d domain.Node, hist []domain.Version, reason string, by Actor) (ReopenResult, error) {
	res := ReopenResult{DraftID: d.ID, Status: d.Status}
	last := hist[len(hist)-1]
	if !strings.HasPrefix(last.Reason, "review: rescope to ") || len(hist) < 2 {
		return res, tagged(invalid("draft %s is already in the review queue", d.ID), ErrConflict)
	}
	var before domain.Node
	if err := json.Unmarshal(hist[len(hist)-2].Snapshot, &before); err != nil {
		return res, fmt.Errorf("decode snapshot: %w", err)
	}
	n, err := s.st.UpdateNode(ctx, d.ID, func(cur domain.Node) (domain.Node, error) {
		if cur.Version != last.Version {
			return cur, tagged(invalid("draft %s changed after the rescope", d.ID), ErrConflict)
		}
		cur.ProjectID, cur.ComponentID = before.ProjectID, before.ComponentID
		return cur, nil
	}, withReason("review: undo rescope", reason), string(by))
	if err != nil {
		return res, wrapStoreErr(err)
	}
	if _, err := s.st.DismissSuggestion(ctx, d.ID); err != nil {
		return res, err
	}
	res.Undone, res.Project = VerdictRescope, s.slugPtr(ctx, n.ProjectID)
	return res, nil
}

// AutoReviewItem is one automatic reviewer action for the inbox history.
type AutoReviewItem struct {
	DraftID    uuid.UUID     `json:"draft_id"`
	Title      string        `json:"title"`
	Kind       domain.Kind   `json:"kind"`
	Status     domain.Status `json:"status"`
	Project    *string       `json:"project"`
	Verdict    string        `json:"verdict"`
	Confidence float64       `json:"confidence"`
	Reason     string        `json:"reason"`
	MergeInto  *uuid.UUID    `json:"merge_into"`
	RescopeTo  *string       `json:"rescope_to"`
	AppliedAt  time.Time     `json:"applied_at"`
	AppliedBy  string        `json:"applied_by"`
	// Undoable is true while POST /drafts/{id}/reopen can revert it.
	Undoable bool `json:"undoable"`
}

// AutoReviewHistory lists the latest actions applied by the reviewer
// itself (actor reviewer:*), newest first.
func (s *Service) AutoReviewHistory(ctx context.Context, limit int) (Listed[AutoReviewItem], error) {
	if limit <= 0 || limit > maxHealthLimit {
		limit = defaultHealthLimit
	}
	rows, err := s.st.AppliedSuggestions(ctx, ReviewerActorPrefix, limit)
	if err != nil {
		return Listed[AutoReviewItem]{}, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return Listed[AutoReviewItem]{}, err
	}
	out := Listed[AutoReviewItem]{Total: len(rows), Items: []AutoReviewItem{}}
	for _, r := range rows {
		it := AutoReviewItem{
			DraftID: r.DraftID, Title: r.Title, Kind: r.Kind, Status: r.Status, Project: cat.slugOf(r.ProjectID),
			Verdict: r.Verdict, Confidence: roundConf(r.Confidence), Reason: r.Reason, MergeInto: r.MergeInto,
			RescopeTo: r.RescopeTo,
		}
		if r.AppliedAt != nil {
			it.AppliedAt = r.AppliedAt.UTC()
		}
		if r.AppliedBy != nil {
			it.AppliedBy = *r.AppliedBy
		}
		switch r.Verdict {
		case VerdictReject, VerdictMerge:
			it.Undoable = r.Status == domain.StatusRejected && r.DismissedAt == nil
		case VerdictRescope:
			it.Undoable = r.Status == domain.StatusDraft && r.DismissedAt == nil
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// slugPtr is slugOf as a pointer (nil = global).
func (s *Service) slugPtr(ctx context.Context, id *uuid.UUID) *string {
	if slug := s.slugOf(ctx, id); slug != "" {
		return &slug
	}
	return nil
}
