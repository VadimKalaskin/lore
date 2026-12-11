package service

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
)

// InboxInput filters GET /api/v1/review (docs/api.md).
type InboxInput struct {
	Project    string
	Kinds      []string
	SourceType string
	Sort       string
	Limit      int
	Cursor     string
	// Verdict keeps drafts whose open reviewer suggestion has this verdict;
	// "none" keeps drafts without one.
	Verdict string
}

// InboxDraft is the draft part of an inbox item.
type InboxDraft struct {
	ID          uuid.UUID       `json:"id"`
	Kind        domain.Kind     `json:"kind"`
	Title       string          `json:"title"`
	Summary     string          `json:"summary,omitempty"`
	Body        string          `json:"body"`
	Status      domain.Status   `json:"status"`
	Project     *string         `json:"project"`
	ProjectID   *uuid.UUID      `json:"project_id"`
	ComponentID *uuid.UUID      `json:"component_id"`
	Tags        []string        `json:"tags"`
	Attrs       json.RawMessage `json:"attrs"`
	Confidence  *float32        `json:"confidence"`
	Evidence    string          `json:"evidence"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdateOf    *uuid.UUID      `json:"update_of"`
	Version     int             `json:"version"`
}

// InboxSource is the document or session a draft was extracted from.
type InboxSource struct {
	ID         uuid.UUID `json:"id"`
	Title      string    `json:"title"`
	URI        string    `json:"uri"`
	SourceType string    `json:"source_type"`
	CreatedAt  time.Time `json:"created_at"`
}

// InboxDuplicate is an active node similar to the draft.
type InboxDuplicate struct {
	ID         uuid.UUID     `json:"id"`
	Kind       domain.Kind   `json:"kind"`
	Title      string        `json:"title"`
	Status     domain.Status `json:"status"`
	Similarity float64       `json:"similarity"`
}

// InboxLink is an edge the draft already has.
type InboxLink struct {
	Type domain.EdgeType `json:"type"`
	ToID uuid.UUID       `json:"to_id"`
	Peer *Peer           `json:"peer"`
}

// InboxItem is one review-queue entry with everything the inbox shows.
type InboxItem struct {
	Draft      InboxDraft       `json:"draft"`
	Source     *InboxSource     `json:"source"`
	UpdateOf   *domain.Node     `json:"update_of"`
	Duplicates []InboxDuplicate `json:"duplicates"`
	Links      []InboxLink      `json:"links"`
	// Suggestion is the LLM reviewer's open verdict (ADR-0009), or null.
	Suggestion *Suggestion `json:"suggestion"`
}

// Inbox is the review queue page with per-kind and per-verdict counts.
type Inbox struct {
	Page[InboxItem]
	Counts map[domain.Kind]int `json:"counts"`
	// Verdicts counts open suggestions by verdict ("none" = no suggestion)
	// under the project, source and kind filters.
	Verdicts map[string]int `json:"verdicts"`
	// Reviewer describes the configured LLM reviewer (null when disabled).
	Reviewer *InboxReviewer `json:"reviewer"`
}

// InboxReviewer tells the inbox how the reviewer runs, e.g. the threshold
// of the "accept confident suggestions" action.
type InboxReviewer struct {
	Model         string   `json:"model"`
	Mode          string   `json:"mode"`
	AutoThreshold float64  `json:"auto_threshold"`
	AutoActions   []string `json:"auto_actions"`
}

// Draft duplicate thresholds for the inbox: the write-time cosine threshold
// and the looser title similarity the TUI already shows.
const (
	inboxMinCosine  = search.DupSimilarity
	inboxMinTrigram = 0.5
)

type inboxCursor struct {
	Confidence float32   `json:"c"`
	CreatedAt  time.Time `json:"t"`
	ID         uuid.UUID `json:"i"`
}

type inboxEntry struct {
	node    domain.Node
	sources []domain.Node
}

// ReviewInbox returns a page of drafts with evidence, source, update target,
// duplicate candidates and links.
func (s *Service) ReviewInbox(ctx context.Context, in InboxInput) (Inbox, error) {
	kinds, err := parseKinds(in.Kinds)
	if err != nil {
		return Inbox{}, err
	}
	if in.SourceType != "" && !slices.Contains(domain.SourceTypes(), in.SourceType) {
		return Inbox{}, tagField(invalid("source_type %q is invalid; one of: %s", in.SourceType, strings.Join(domain.SourceTypes(), ", ")), "source_type")
	}
	sortBy := in.Sort
	if sortBy == "" {
		sortBy = "created_at"
	}
	if in.Verdict != "" && in.Verdict != "none" && !isVerdict(in.Verdict) {
		return Inbox{}, tagField(invalid("verdict %q is invalid; one of: %s, none", in.Verdict, strings.Join(Verdicts, ", ")), "verdict")
	}
	if sortBy != "created_at" && sortBy != "confidence" {
		return Inbox{}, tagField(invalid("sort %q is invalid; one of: created_at, confidence", in.Sort), "sort")
	}
	var after *inboxCursor
	if in.Cursor != "" {
		after = &inboxCursor{}
		if err := decodeCursor(in.Cursor, after); err != nil {
			return Inbox{}, err
		}
	}
	var projectFilter *uuid.UUID
	if in.Project != "" {
		sc, err := s.ResolveScope(ctx, in.Project)
		if err != nil {
			return Inbox{}, err
		}
		nobody := uuid.Nil
		projectFilter = &nobody
		if sc.Project != nil {
			projectFilter = sc.ProjectID()
		}
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return Inbox{}, err
	}
	drafts, err := s.st.Drafts(ctx, 100_000)
	if err != nil {
		return Inbox{}, err
	}
	out := Inbox{Page: Page[InboxItem]{Items: []InboxItem{}}, Counts: map[domain.Kind]int{}, Verdicts: map[string]int{}}
	if r := s.reviewer; r.Kind != "" && r.Kind != "noop" {
		actions := r.AutoActions
		if actions == nil {
			actions = []string{}
		}
		out.Reviewer = &InboxReviewer{Model: r.Model, Mode: r.Mode, AutoThreshold: r.AutoThreshold, AutoActions: actions}
	}
	draftIDs := make([]uuid.UUID, len(drafts))
	for i, d := range drafts {
		draftIDs[i] = d.ID
	}
	suggestions, err := s.suggestionsFor(ctx, draftIDs)
	if err != nil {
		return Inbox{}, err
	}
	verdictOf := func(id uuid.UUID) string {
		if sg, ok := suggestions[id]; ok && sg.AppliedAt == nil {
			return sg.Verdict
		}
		return "none"
	}
	var entries []inboxEntry
	for _, d := range drafts {
		if projectFilter != nil && laneOf(d.ProjectID) != *projectFilter {
			continue
		}
		srcs, err := s.st.DerivedFrom(ctx, d.ID)
		if err != nil {
			return Inbox{}, err
		}
		if in.SourceType != "" && sourceTypeOf(srcs) != in.SourceType {
			continue
		}
		out.Counts[d.Kind]++
		if len(kinds) > 0 && !slices.Contains(kinds, d.Kind) {
			continue
		}
		v := verdictOf(d.ID)
		out.Verdicts[v]++
		if in.Verdict != "" && v != in.Verdict {
			continue
		}
		entries = append(entries, inboxEntry{node: d, sources: srcs})
	}
	key := func(n domain.Node) inboxCursor {
		c := float32(-1)
		if n.Confidence != nil {
			c = *n.Confidence
		}
		return inboxCursor{Confidence: c, CreatedAt: n.CreatedAt, ID: n.ID}
	}
	compare := func(a, b inboxCursor) int {
		byTime := cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID.String(), b.ID.String()))
		if sortBy == "confidence" {
			return cmp.Or(cmp.Compare(b.Confidence, a.Confidence), byTime)
		}
		return byTime
	}
	slices.SortFunc(entries, func(a, b inboxEntry) int { return compare(key(a.node), key(b.node)) })
	out.Total = len(entries)
	limit := pageSize(in.Limit)
	var page []inboxEntry
	for _, e := range entries {
		if after != nil && compare(key(e.node), *after) <= 0 {
			continue
		}
		if len(page) == limit {
			c := key(page[limit-1].node)
			out.NextCursor = encodeCursor(c)
			break
		}
		page = append(page, e)
	}
	for _, e := range page {
		it, err := s.inboxItem(ctx, e, cat)
		if err != nil {
			return Inbox{}, err
		}
		if sg, ok := suggestions[e.node.ID]; ok {
			it.Suggestion = suggestionView(sg)
			s.mergeTitle(ctx, it.Suggestion)
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func sourceTypeOf(srcs []domain.Node) string {
	if len(srcs) == 0 {
		return "manual"
	}
	var a domain.SourceAttrs
	_ = json.Unmarshal(srcs[0].Attrs, &a)
	return a.SourceType
}

func (s *Service) inboxItem(ctx context.Context, e inboxEntry, cat *catalog) (InboxItem, error) {
	d := e.node
	it := InboxItem{
		Draft: InboxDraft{
			ID: d.ID, Kind: d.Kind, Title: d.Title, Summary: d.Summary, Body: d.Body, Status: d.Status,
			Project: cat.slugOf(d.ProjectID), ProjectID: d.ProjectID, ComponentID: d.ComponentID, Tags: d.Tags,
			Attrs: d.Attrs, Confidence: d.Confidence, Evidence: d.Evidence, CreatedBy: d.CreatedBy,
			CreatedAt: d.CreatedAt, UpdateOf: d.UpdateOf, Version: d.Version,
		},
		Duplicates: []InboxDuplicate{}, Links: []InboxLink{},
	}
	if len(e.sources) > 0 {
		src := e.sources[0]
		var a domain.SourceAttrs
		_ = json.Unmarshal(src.Attrs, &a)
		it.Source = &InboxSource{ID: src.ID, Title: src.Title, URI: a.URI, SourceType: a.SourceType, CreatedAt: src.CreatedAt}
	}
	if d.UpdateOf != nil {
		if t, err := s.st.GetNode(ctx, *d.UpdateOf); err == nil {
			it.UpdateOf = &t
		}
	}
	dups, err := s.st.DraftDuplicates(ctx, d.ID, inboxMinCosine, inboxMinTrigram)
	if err != nil {
		return it, err
	}
	for _, c := range dups {
		if d.UpdateOf != nil && c.ID == *d.UpdateOf {
			continue
		}
		it.Duplicates = append(it.Duplicates, InboxDuplicate{
			ID: c.ID, Kind: domain.Kind(c.Kind), Title: c.Title, Status: domain.Status(c.Status),
			Similarity: float64(int(c.Similarity*1000+0.5)) / 1000,
		})
	}
	edges, err := s.st.EdgesTouching(ctx, []uuid.UUID{d.ID}, nil)
	if err != nil {
		return it, err
	}
	var peerIDs []uuid.UUID
	for _, ed := range edges {
		if ed.FromID == d.ID && ed.Type != domain.EdgeDerivedFrom {
			peerIDs = append(peerIDs, ed.ToID)
		}
	}
	if len(peerIDs) > 0 {
		peers, err := s.st.GetNodes(ctx, peerIDs)
		if err != nil {
			return it, err
		}
		byID := map[uuid.UUID]domain.Node{}
		for _, p := range peers {
			byID[p.ID] = p
		}
		for _, ed := range edges {
			if ed.FromID != d.ID || ed.Type == domain.EdgeDerivedFrom {
				continue
			}
			l := InboxLink{Type: ed.Type, ToID: ed.ToID}
			if p, ok := byID[ed.ToID]; ok {
				l.Peer = &Peer{ID: p.ID, Kind: p.Kind, Title: p.Title, Status: p.Status}
			}
			it.Links = append(it.Links, l)
		}
	}
	return it, nil
}

// ReviewOutcome is the result of approve and merge.
type ReviewOutcome struct {
	ID      uuid.UUID     `json:"id"`
	Status  domain.Status `json:"status"`
	Version int           `json:"version,omitempty"`
	DraftID uuid.UUID     `json:"draft_id"`
}

// MergeDraft folds a draft into an active node of the same kind.
// Without a patch the draft body is appended to the target (ADR-0004);
// with a patch the patch is applied to the target instead.
func (s *Service) MergeDraft(ctx context.Context, id, into uuid.UUID, patch *Patch, reason string, by Actor) (domain.Node, error) {
	d, err := s.draft(ctx, id)
	if err != nil {
		return d, err
	}
	target, err := s.st.GetNode(ctx, into)
	if err != nil {
		return target, tagField(wrapStoreErr(err), "into_id")
	}
	if target.Kind != d.Kind {
		return target, tagField(invalid("merge target %s is a %s, the draft is a %s", into, target.Kind, d.Kind), "into_id")
	}
	if target.Status != domain.StatusActive {
		return target, tagField(tagged(invalid("merge target %s is %s; merge into an active node", into, target.Status), ErrConflict), "into_id")
	}
	n, err := s.st.UpdateNode(ctx, into, func(cur domain.Node) (domain.Node, error) {
		if cur.Status != domain.StatusActive {
			return cur, tagged(invalid("merge target %s is %s; merge into an active node", into, cur.Status), ErrConflict)
		}
		next, err := applyEdit(cur, patch)
		if err != nil {
			return cur, err
		}
		if patch == nil {
			if body := strings.TrimSpace(d.Body); body != "" && !strings.Contains(next.Body, body) {
				if strings.TrimSpace(next.Body) == "" {
					next.Body = body
				} else {
					next.Body = strings.TrimRight(next.Body, "\n") + "\n\n" + body
				}
			}
		}
		next.Tags = unionTags(next.Tags, d.Tags)
		return next, nil
	}, withReason("review: merge draft "+id.String(), reason), string(by))
	if err != nil {
		return n, wrapStoreErr(err)
	}
	if err := s.closeDraft(ctx, d, into, "merged into", by); err != nil {
		return n, err
	}
	return s.st.GetNode(ctx, into)
}

// BulkResult is the outcome of one draft in a bulk action.
type BulkResult struct {
	DraftID uuid.UUID     `json:"draft_id"`
	OK      bool          `json:"ok"`
	ID      *uuid.UUID    `json:"id,omitempty"`
	Status  domain.Status `json:"status,omitempty"`
	Version int           `json:"version,omitempty"`
	Error   error         `json:"-"`
}

// MaxBulk bounds bulk approve/reject.
const MaxBulk = 200

// BulkReview approves or rejects drafts one by one, each in its own
// transaction: one failure does not roll back the others.
func (s *Service) BulkReview(ctx context.Context, ids []uuid.UUID, approve bool, reason string, by Actor) ([]BulkResult, error) {
	if len(ids) == 0 || len(ids) > MaxBulk {
		return nil, tagField(invalid("ids must hold 1..%d draft ids, got %d", MaxBulk, len(ids)), "ids")
	}
	out := make([]BulkResult, 0, len(ids))
	for _, id := range ids {
		r := BulkResult{DraftID: id}
		if approve {
			n, err := s.ApproveWithReason(ctx, id, nil, reason, by)
			if err != nil {
				r.Error = err
			} else {
				r.OK, r.ID, r.Status, r.Version = true, &n.ID, n.Status, n.Version
			}
		} else if err := s.Reject(ctx, id, reason, by); err != nil {
			r.Error = err
		} else {
			r.OK, r.ID, r.Status = true, &id, domain.StatusRejected
		}
		out = append(out, r)
	}
	return out, nil
}
