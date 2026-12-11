package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// SourceRef is a short reference to the source of a draft.
type SourceRef struct {
	ID         uuid.UUID `json:"id"`
	Title      string    `json:"title"`
	URI        string    `json:"uri"`
	SourceType string    `json:"source_type"`
}

// DraftView is one review-queue item: the draft with its evidence,
// sources and duplicate candidates.
type DraftView struct {
	Node    domain.Node `json:"node"`
	Project string      `json:"project,omitempty"`
	Sources []SourceRef `json:"sources"`
	// UpdateOf is the node this draft proposes to update, if any.
	UpdateOf *domain.Node `json:"update_of,omitempty"`
	// Candidates are other active nodes with similar titles.
	Candidates []Candidate `json:"candidates"`
	// Suggestion is the LLM reviewer's open verdict, if any (ADR-0009).
	Suggestion *Suggestion `json:"suggestion,omitempty"`
}

// ReviewQueue returns up to limit drafts, oldest first, and the queue size.
func (s *Service) ReviewQueue(ctx context.Context, limit int) ([]DraftView, int, error) {
	if limit <= 0 {
		limit = 50
	}
	total, err := s.st.CountDrafts(ctx)
	if err != nil {
		return nil, 0, err
	}
	nodes, err := s.st.Drafts(ctx, limit)
	if err != nil {
		return nil, 0, err
	}
	out := make([]DraftView, 0, len(nodes))
	for _, n := range nodes {
		v, err := s.draftView(ctx, n)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, nil
}

// Draft returns one review-queue item.
func (s *Service) Draft(ctx context.Context, id uuid.UUID) (DraftView, error) {
	n, err := s.draft(ctx, id)
	if err != nil {
		return DraftView{}, err
	}
	return s.draftView(ctx, n)
}

func (s *Service) draftView(ctx context.Context, n domain.Node) (DraftView, error) {
	v := DraftView{Node: n, Project: s.slugOf(ctx, n.ProjectID), Sources: []SourceRef{}, Candidates: []Candidate{}}
	srcs, err := s.st.DerivedFrom(ctx, n.ID)
	if err != nil {
		return v, err
	}
	for _, src := range srcs {
		var a domain.SourceAttrs
		_ = json.Unmarshal(src.Attrs, &a)
		v.Sources = append(v.Sources, SourceRef{ID: src.ID, Title: src.Title, URI: a.URI, SourceType: a.SourceType})
	}
	if n.UpdateOf != nil {
		if t, err := s.st.GetNode(ctx, *n.UpdateOf); err == nil {
			v.UpdateOf = &t
		}
	}
	similar, err := s.st.SimilarTitles(ctx, n.Kind, n.ProjectID, n.Title, 0.5)
	if err != nil {
		return v, err
	}
	for _, c := range similar {
		if n.UpdateOf != nil && c.ID == *n.UpdateOf {
			continue
		}
		v.Candidates = append(v.Candidates, Candidate{ID: c.ID, Kind: c.Kind, Title: c.Title, Status: c.Status})
	}
	if v.Suggestion, err = s.SuggestionOf(ctx, n.ID); err != nil {
		return v, err
	}
	return v, nil
}

func (s *Service) draft(ctx context.Context, id uuid.UUID) (domain.Node, error) {
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		return n, wrapStoreErr(err)
	}
	if n.Status != domain.StatusDraft {
		return n, tagged(invalid("node %s is %s, not a draft in the review queue", id, n.Status), ErrConflict)
	}
	return n, nil
}

// applyEdit applies an optional reviewer edit (title, body, tags, attrs
// merge) to a draft copy; status is not editable here.
func applyEdit(n domain.Node, edit *Patch) (domain.Node, error) {
	if edit == nil {
		return n, nil
	}
	if edit.Status != nil {
		return n, invalid("status cannot be edited during review; use approve or reject")
	}
	if edit.Title != nil {
		if strings.TrimSpace(*edit.Title) == "" {
			return n, invalid("title must not be empty")
		}
		oldTitle := n.Title
		n.Title = strings.TrimSpace(*edit.Title)
		// A convention whose rule was defaulted from the title follows it.
		if n.Kind == domain.KindConvention {
			if a, err := domain.DecodeConvention(n.Attrs); err == nil && a.Rule == oldTitle {
				a.Rule = n.Title
				if raw, err := json.Marshal(a); err == nil {
					n.Attrs = raw
				}
			}
		}
	}
	if edit.Summary != nil {
		if err := checkSummary(*edit.Summary); err != nil {
			return n, err
		}
		n.Summary = strings.TrimSpace(*edit.Summary)
	}
	if edit.Body != nil {
		n.Body = *edit.Body
	}
	if edit.Tags != nil {
		n.Tags = normalizeTags(*edit.Tags)
	}
	if edit.Attrs != nil {
		merged, err := mergeAttrs(n.Attrs, edit.Attrs)
		if err != nil {
			return n, err
		}
		if n.Attrs, err = domain.NormalizeAttrs(n.Kind, n.Title, merged); err != nil {
			return n, invalid("%v", err)
		}
	}
	return n, nil
}

// Approve accepts a draft, optionally edited first (edit+approve). A plain
// draft becomes active. An update proposal (update_of) is applied to its
// target instead: the target gets the draft's title, body and attrs and its
// sources (and its summary), and the draft is closed as `rejected` with reason "applied to"
// (ADR-0004). The returned node is the one that is now active.
func (s *Service) Approve(ctx context.Context, id uuid.UUID, edit *Patch, by Actor) (domain.Node, error) {
	return s.ApproveWithReason(ctx, id, edit, "", by)
}

// ApproveWithReason is Approve with a reviewer's reason for the history
// ("" = the default reason).
func (s *Service) ApproveWithReason(ctx context.Context, id uuid.UUID, edit *Patch, reason string, by Actor) (domain.Node, error) {
	d, err := s.draft(ctx, id)
	if err != nil {
		return d, err
	}
	d, err = applyEdit(d, edit)
	if err != nil {
		return d, err
	}
	if d.UpdateOf == nil {
		n, err := s.st.UpdateNode(ctx, id, func(cur domain.Node) (domain.Node, error) {
			if cur.Status != domain.StatusDraft {
				return cur, tagged(invalid("node %s is no longer a draft", id), ErrConflict)
			}
			d.Status = domain.StatusActive
			d.Version = cur.Version
			return d, nil
		}, withReason(reviewReason("approve", edit), reason), string(by))
		return n, wrapStoreErr(err)
	}
	target := *d.UpdateOf
	n, err := s.st.UpdateNode(ctx, target, func(cur domain.Node) (domain.Node, error) {
		if err := updatable(cur); err != nil {
			return cur, err
		}
		if cur.Kind != d.Kind {
			return cur, invalid("update_of %s has kind %s, draft is %s", target, cur.Kind, d.Kind)
		}
		cur.Title, cur.Summary, cur.Body, cur.Attrs = d.Title, d.Summary, d.Body, d.Attrs
		cur.Tags = unionTags(cur.Tags, d.Tags)
		return cur, nil
	}, withReason("review: apply update from draft "+id.String(), reason), string(by))
	if err != nil {
		return n, wrapStoreErr(err)
	}
	if err := s.closeDraft(ctx, d, target, "applied to", by); err != nil {
		return n, err
	}
	return s.st.GetNode(ctx, target)
}

// Reject closes a draft; its quote is remembered and never re-proposed.
func (s *Service) Reject(ctx context.Context, id uuid.UUID, reason string, by Actor) error {
	if _, err := s.draft(ctx, id); err != nil {
		return err
	}
	r := "review: reject"
	if strings.TrimSpace(reason) != "" {
		r += ": " + strings.TrimSpace(reason)
	}
	_, err := s.st.UpdateNode(ctx, id, func(cur domain.Node) (domain.Node, error) {
		if cur.Status != domain.StatusDraft {
			return cur, tagged(invalid("node %s is no longer a draft", id), ErrConflict)
		}
		cur.Status = domain.StatusRejected
		return cur, nil
	}, r, string(by))
	return wrapStoreErr(err)
}

// MergeInto folds a draft into an existing node: the draft body is appended
// to the target (unless already there), the target gains the draft's tags
// and sources, and the draft is closed as `rejected` with reason "merged
// into" (ADR-0004).
func (s *Service) MergeInto(ctx context.Context, id, into uuid.UUID, by Actor) (domain.Node, error) {
	d, err := s.draft(ctx, id)
	if err != nil {
		return d, err
	}
	if id == into {
		return d, invalid("cannot merge a draft into itself")
	}
	n, err := s.st.UpdateNode(ctx, into, func(cur domain.Node) (domain.Node, error) {
		if err := updatable(cur); err != nil {
			return cur, err
		}
		if cur.Status == domain.StatusDraft {
			return cur, invalid("merge target %s is itself a draft; approve it first", into)
		}
		if cur.Kind.IsServiceKind() {
			return cur, invalid("cannot merge into a %s node", cur.Kind)
		}
		if body := strings.TrimSpace(d.Body); body != "" && !strings.Contains(cur.Body, body) {
			if strings.TrimSpace(cur.Body) == "" {
				cur.Body = body
			} else {
				cur.Body = strings.TrimRight(cur.Body, "\n") + "\n\n" + body
			}
		}
		cur.Tags = unionTags(cur.Tags, d.Tags)
		return cur, nil
	}, "review: merge draft "+id.String(), string(by))
	if err != nil {
		return n, wrapStoreErr(err)
	}
	if err := s.closeDraft(ctx, d, into, "merged into", by); err != nil {
		return n, err
	}
	return s.st.GetNode(ctx, into)
}

// closeDraft copies the draft's derived_from edges to target and marks the
// draft rejected with a reason naming the target.
func (s *Service) closeDraft(ctx context.Context, d domain.Node, target uuid.UUID, verb string, by Actor) error {
	srcs, err := s.st.DerivedFrom(ctx, d.ID)
	if err != nil {
		return err
	}
	links := make([]domain.Link, 0, len(srcs))
	for _, src := range srcs {
		links = append(links, domain.Link{Type: domain.EdgeDerivedFrom, ToID: src.ID})
	}
	if len(links) > 0 {
		if err := s.st.AddLinks(ctx, target, links, string(by)); err != nil {
			return wrapStoreErr(err)
		}
	}
	_, err = s.st.UpdateNode(ctx, d.ID, func(cur domain.Node) (domain.Node, error) {
		cur.Status = domain.StatusRejected
		return cur, nil
	}, fmt.Sprintf("review: %s %s", verb, target), string(by))
	return wrapStoreErr(err)
}

// withReason appends a reviewer's reason to a generated history reason.
func withReason(base, reason string) string {
	if r := strings.TrimSpace(reason); r != "" {
		return base + ": " + r
	}
	return base
}

func reviewReason(action string, edit *Patch) string {
	if edit != nil {
		return "review: edit+" + action
	}
	return "review: " + action
}

func unionTags(a, b []string) []string {
	out := slices.Clone(a)
	for _, t := range b {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}
