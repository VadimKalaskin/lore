package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
)

// Outcomes of closed drafts (human review decisions, ADR-0009).
const (
	OutcomeApprove = "approve"
	OutcomeReject  = "reject"
	OutcomeMerge   = "merge"
)

// ClosedDraft is a draft a human decided on, with the draft as proposed.
type ClosedDraft struct {
	Draft     domain.Node // version 1: the draft as proposed
	Outcome   string      // approve, reject or merge
	Reason    string      // the reviewer's reason, without the "review: …" prefix
	Target    *uuid.UUID  // merge target or the node an update was applied to
	DecidedAt time.Time
	DecidedBy string
}

// ClosedDrafts returns the human review decisions on drafts created since
// since (zero = all). Labels come from the history reasons: a merge or an
// applied update also closes the draft as "rejected". Decisions made by
// the reviewer itself (actor reviewer:*) and reopened drafts are left out.
// It only reads nodes and node_versions.
func (s *Service) ClosedDrafts(ctx context.Context, since time.Time) ([]ClosedDraft, error) {
	rows, err := s.st.DraftDecisions(ctx, since)
	if err != nil {
		return nil, err
	}
	var out []ClosedDraft
	flush := func(c *ClosedDraft, status domain.Status) {
		if c != nil && status != domain.StatusDraft {
			out = append(out, *c)
		}
	}
	var cur *ClosedDraft
	var curID uuid.UUID
	var curStatus domain.Status
	for _, r := range rows {
		if r.ID != curID {
			flush(cur, curStatus)
			cur, curID, curStatus = nil, r.ID, r.Status
		}
		if strings.HasPrefix(r.Reason, "review: reopen") || strings.HasPrefix(r.Reason, "review: undo") {
			cur = nil
			continue
		}
		outcome, reason, target, ok := ParseReviewReason(r.Reason)
		if !ok || strings.HasPrefix(r.ChangedBy, ReviewerActorPrefix) {
			continue
		}
		cur = &ClosedDraft{Draft: r.Proposed, Outcome: outcome, Reason: reason, Target: target, DecidedAt: r.DecidedAt, DecidedBy: r.ChangedBy}
	}
	flush(cur, curStatus)
	return out, nil
}

// ParseReviewReason labels a node_versions reason written by the review
// operations: approve / edit+approve / applied to → approve, reject →
// reject, merged into → merge. ok is false for any other reason.
func ParseReviewReason(r string) (outcome, reason string, target *uuid.UUID, ok bool) {
	rest, found := strings.CutPrefix(r, "review: ")
	if !found {
		return "", "", nil, false
	}
	parseTarget := func(s string) (*uuid.UUID, string) {
		f := strings.Fields(s)
		if len(f) == 0 {
			return nil, ""
		}
		id, err := uuid.Parse(f[0])
		if err != nil {
			return nil, ""
		}
		tail := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, f[0]), ":"))
		return &id, tail
	}
	switch {
	case strings.HasPrefix(rest, "approve"), strings.HasPrefix(rest, "edit+approve"):
		_, after, _ := strings.Cut(rest, ":")
		return OutcomeApprove, strings.TrimSpace(after), nil, true
	case strings.HasPrefix(rest, "applied to "):
		t, tail := parseTarget(strings.TrimPrefix(rest, "applied to "))
		return OutcomeApprove, tail, t, true
	case strings.HasPrefix(rest, "merged into "):
		t, tail := parseTarget(strings.TrimPrefix(rest, "merged into "))
		return OutcomeMerge, tail, t, true
	case strings.HasPrefix(rest, "reject"):
		_, after, _ := strings.Cut(rest, ":")
		return OutcomeReject, strings.TrimSpace(after), nil, true
	}
	return "", "", nil, false
}

// ContextNode is an existing node shown to the reviewer.
type ContextNode struct {
	ID      uuid.UUID     `json:"id"`
	Kind    domain.Kind   `json:"kind"`
	Title   string        `json:"title"`
	Summary string        `json:"summary,omitempty"`
	Body    string        `json:"body,omitempty"`
	Project string        `json:"project"`
	Status  domain.Status `json:"status"`
}

// ReviewExample is a past human decision on a similar draft.
type ReviewExample struct {
	Draft   ContextNode `json:"draft"`
	Outcome string      `json:"outcome"`
	Reason  string      `json:"reason,omitempty"`
	Target  string      `json:"target,omitempty"` // title of the merge/update target
}

// ReviewContext is everything the reviewer model sees about one draft.
type ReviewContext struct {
	Draft    domain.Node
	Project  string // slug or "global"
	Sources  []SourceRef
	UpdateOf *ContextNode
	// Similar are active nodes (merge candidates are those of the draft's kind).
	Similar     []ContextNode
	Conventions []string
	Examples    []ReviewExample
	Projects    []string
}

// Candidate ids the model may merge into (Similar of the draft's kind).
func (c ReviewContext) MergeCandidates() []uuid.UUID {
	var out []uuid.UUID
	for _, n := range c.Similar {
		if n.Kind == c.Draft.Kind {
			out = append(out, n.ID)
		}
	}
	return out
}

// ReviewContextOptions bounds what ReviewContextFor gathers.
type ReviewContextOptions struct {
	// Similar and Examples cap the lists (defaults 8 and 12).
	Similar, Examples int
	// History is the pool of past decisions (ClosedDrafts); nil = none.
	History []ClosedDraft
	// AsOf replays the state before this moment (eval): nodes, decisions
	// and conventions newer than it are hidden and changed nodes are shown
	// as they were. Zero = now.
	AsOf time.Time
}

// Body clip lengths for the prompt.
const (
	ctxBodyRunes     = 600
	exampleBodyRunes = 240
	maxConventions   = 40
)

var reviewKinds = []domain.Kind{
	domain.KindDecision, domain.KindConvention, domain.KindPlan, domain.KindCommitment,
	domain.KindChange, domain.KindNote, domain.KindTerm,
}

// ReviewContextFor gathers the reviewer context of draft d (the live draft,
// or in eval the draft as proposed): similar active nodes and duplicate
// candidates, the conventions in effect for its project, the known project
// slugs and the nearest past human decisions. It only reads.
func (s *Service) ReviewContextFor(ctx context.Context, d domain.Node, opt ReviewContextOptions) (ReviewContext, error) {
	if opt.Similar <= 0 {
		opt.Similar = 8
	}
	if opt.Examples <= 0 {
		opt.Examples = 12
	}
	asOf := opt.AsOf
	replay := !asOf.IsZero()
	if !replay {
		asOf = s.now()
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return ReviewContext{}, err
	}
	out := ReviewContext{Draft: d, Project: ScopeGlobal, Sources: []SourceRef{}}
	if slug := cat.slugOf(d.ProjectID); slug != nil {
		out.Project = *slug
	}
	for _, p := range cat.projects {
		if !replay || p.CreatedAt.Before(asOf) {
			out.Projects = append(out.Projects, cat.slug[p.ID])
		}
	}
	slices.Sort(out.Projects)
	srcs, err := s.st.DerivedFrom(ctx, d.ID)
	if err != nil {
		return out, err
	}
	for _, src := range srcs {
		var a domain.SourceAttrs
		_ = json.Unmarshal(src.Attrs, &a)
		out.Sources = append(out.Sources, SourceRef{ID: src.ID, Title: src.Title, URI: a.URI, SourceType: a.SourceType})
	}
	view := func(n domain.Node, bodyRunes int) ContextNode {
		proj := ScopeGlobal
		if slug := cat.slugOf(n.ProjectID); slug != nil {
			proj = *slug
		}
		return ContextNode{ID: n.ID, Kind: n.Kind, Title: n.Title, Summary: n.Summary, Body: domain.Clip(strings.TrimSpace(n.Body), bodyRunes),
			Project: proj, Status: n.Status}
	}
	if d.UpdateOf != nil {
		if t, ok, err := s.nodeAsOf(ctx, *d.UpdateOf, asOf, replay); err != nil {
			return out, err
		} else if ok {
			v := view(t, ctxBodyRunes)
			out.UpdateOf = &v
		}
	}

	// Similar active nodes: hybrid search plus the inbox duplicate check.
	query := strings.TrimSpace(d.Title + " " + d.Summary + " " + domain.Clip(d.Body, 300))
	statuses := []domain.Status{domain.StatusActive}
	if replay {
		statuses = append(statuses, domain.StatusSuperseded, domain.StatusArchived)
	}
	hits, err := s.search.Search(ctx, search.Query{Text: query, ProjectID: d.ProjectID, Kinds: reviewKinds, Statuses: statuses, Limit: opt.Similar * 3})
	if err != nil {
		return out, err
	}
	ids := make([]uuid.UUID, 0, len(hits.Hits)+5)
	if !replay {
		dups, err := s.st.DraftDuplicates(ctx, d.ID, inboxMinCosine, inboxMinTrigram)
		if err != nil {
			return out, err
		}
		for _, c := range dups {
			ids = append(ids, c.ID)
		}
	}
	for _, h := range hits.Hits {
		ids = append(ids, h.ID)
	}
	seen := map[uuid.UUID]bool{d.ID: true}
	if d.UpdateOf != nil {
		seen[*d.UpdateOf] = true
	}
	for _, id := range ids {
		if seen[id] || len(out.Similar) >= opt.Similar {
			continue
		}
		seen[id] = true
		n, ok, err := s.nodeAsOf(ctx, id, asOf, replay)
		if err != nil {
			return out, err
		}
		if ok && n.Status == domain.StatusActive {
			out.Similar = append(out.Similar, view(n, ctxBodyRunes))
		}
	}

	// Conventions in effect for the draft's project (or the global ones).
	sc := Scope{}
	if d.ProjectID != nil {
		if p, err := s.st.GetNode(ctx, *d.ProjectID); err == nil {
			sc.Project = &p
		}
	}
	res, _, err := s.resolve(ctx, sc, "")
	if err != nil {
		return out, err
	}
	for _, c := range res.Conventions {
		if len(out.Conventions) == maxConventions {
			break
		}
		if replay && !c.Node.CreatedAt.Before(asOf) {
			continue
		}
		line := fmt.Sprintf("[%s, %s, %s] %s", c.Attrs.Enforcement, c.Attrs.Category, c.Level, domain.Clip(c.Attrs.Rule, 160))
		out.Conventions = append(out.Conventions, line)
	}

	out.Examples, err = s.reviewExamples(ctx, d, query, opt, asOf, view)
	return out, err
}

// reviewExamples picks past human decisions for few-shot: the nearest
// closed drafts by hybrid search, filled up with the most recent decisions
// of each outcome. The judged draft and anything decided at or after asOf
// are never included.
func (s *Service) reviewExamples(ctx context.Context, d domain.Node, query string, opt ReviewContextOptions,
	asOf time.Time, view func(domain.Node, int) ContextNode) ([]ReviewExample, error) {
	pool := map[uuid.UUID]ClosedDraft{}
	for _, c := range opt.History {
		if c.Draft.ID != d.ID && c.DecidedAt.Before(asOf) && c.Draft.CreatedAt.Before(asOf) {
			pool[c.Draft.ID] = c
		}
	}
	if len(pool) == 0 {
		return []ReviewExample{}, nil
	}
	hits, err := s.search.Search(ctx, search.Query{
		Text: query, ProjectID: d.ProjectID, Kinds: reviewKinds, Limit: 80,
		Statuses: []domain.Status{domain.StatusActive, domain.StatusRejected, domain.StatusSuperseded, domain.StatusArchived},
	})
	if err != nil {
		return nil, err
	}
	var picked []ClosedDraft
	used := map[uuid.UUID]bool{}
	for _, h := range hits.Hits {
		if c, ok := pool[h.ID]; ok && !used[h.ID] && len(picked) < opt.Examples {
			picked, used[h.ID] = append(picked, c), true
		}
	}
	if len(picked) < opt.Examples {
		// Too few neighbours: add the latest decisions round-robin across
		// outcomes so the model still sees the owner's base rates.
		byOutcome := map[string][]ClosedDraft{}
		for _, c := range opt.History {
			if p, ok := pool[c.Draft.ID]; ok && !used[c.Draft.ID] {
				byOutcome[c.Outcome] = append(byOutcome[c.Outcome], p)
			}
		}
		for _, list := range byOutcome {
			slices.SortFunc(list, func(a, b ClosedDraft) int { return b.DecidedAt.Compare(a.DecidedAt) })
		}
		for i := 0; len(picked) < opt.Examples; i++ {
			added := false
			for _, o := range []string{OutcomeReject, OutcomeApprove, OutcomeMerge} {
				if i < len(byOutcome[o]) && len(picked) < opt.Examples {
					picked, added = append(picked, byOutcome[o][i]), true
				}
			}
			if !added {
				break
			}
		}
	}
	out := make([]ReviewExample, 0, len(picked))
	for _, c := range picked {
		ex := ReviewExample{Draft: view(c.Draft, exampleBodyRunes), Outcome: c.Outcome, Reason: domain.Clip(c.Reason, 200)}
		ex.Draft.Status = ""
		if c.Target != nil {
			if t, err := s.st.GetNode(ctx, *c.Target); err == nil {
				ex.Target = t.Title
			}
		}
		out = append(out, ex)
	}
	return out, nil
}

// nodeAsOf returns node id as it was just before asOf when replaying (from
// its version history), or as it is now. ok is false when it did not exist
// yet.
func (s *Service) nodeAsOf(ctx context.Context, id uuid.UUID, asOf time.Time, replay bool) (domain.Node, bool, error) {
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		return n, false, nil
	}
	if !replay || n.UpdatedAt.Before(asOf) {
		return n, !replay || n.CreatedAt.Before(asOf), nil
	}
	if !n.CreatedAt.Before(asOf) {
		return n, false, nil
	}
	hist, err := s.st.History(ctx, id)
	if err != nil {
		return n, false, err
	}
	var snap json.RawMessage
	for _, v := range hist {
		if v.CreatedAt.Before(asOf) {
			snap = v.Snapshot
		}
	}
	if snap == nil {
		return n, false, nil
	}
	var old domain.Node
	if err := json.Unmarshal(snap, &old); err != nil {
		return n, false, nil
	}
	return old, true, nil
}
