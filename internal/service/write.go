package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/store"
)

// titleDupSimilarity is the trigram similarity above which an active node of
// the same kind and project counts as a duplicate candidate. It backs up the
// cosine ≥ 0.92 check (search.DupSimilarity) while Ollama is down or the
// neighbour's embedding is still pending (ADR-0002).
const titleDupSimilarity = 0.9

// LinkInput is a requested outgoing edge.
type LinkInput struct {
	Type string `json:"type"`
	ToID string `json:"to_id"`
}

// WriteInput is the shared input of remember, propose and supersede.
type WriteInput struct {
	Kind       string
	Title      string
	Summary    string
	Body       string
	Project    string
	Attrs      json.RawMessage
	Tags       []string
	Links      []LinkInput
	Force      bool
	UpdateOf   string
	Evidence   string
	Confidence *float32
}

// Candidate is a possible duplicate of a node being written.
type Candidate struct {
	ID     uuid.UUID     `json:"id"`
	Kind   domain.Kind   `json:"kind"`
	Title  string        `json:"title"`
	Status domain.Status `json:"status"`
}

// WriteResult is {id, status} or {duplicate_candidates}.
type WriteResult struct {
	ID                  *uuid.UUID    `json:"id,omitempty"`
	Status              domain.Status `json:"status,omitempty"`
	DuplicateCandidates []Candidate   `json:"duplicate_candidates,omitempty"`
}

type prepared struct {
	kind  domain.Kind
	scope Scope
	attrs json.RawMessage
	links []domain.Link
	tags  []string
}

func (s *Service) prepare(ctx context.Context, in WriteInput, inherit *domain.Node) (prepared, error) {
	var p prepared
	if in.Kind == "" && inherit != nil {
		in.Kind = string(inherit.Kind)
	}
	k, err := domain.ParseKind(in.Kind)
	if err != nil {
		return p, invalid("%v", err)
	}
	if k.IsServiceKind() {
		return p, invalid("kind %s is created by the system and cannot be written; writable kinds: %s",
			k, kindList(domain.WritableKinds()))
	}
	if strings.TrimSpace(in.Title) == "" {
		return p, invalid("title is required")
	}
	if err := checkSummary(in.Summary); err != nil {
		return p, err
	}
	p.kind = k
	if in.Project == "" && inherit != nil {
		p.scope = Scope{}
		if inherit.ProjectID != nil {
			proj, err := s.st.GetNode(ctx, *inherit.ProjectID)
			if err != nil {
				return p, err
			}
			p.scope.Project = &proj
		}
		if inherit.ComponentID != nil {
			comp, err := s.st.GetNode(ctx, *inherit.ComponentID)
			if err != nil {
				return p, err
			}
			p.scope.Component = &comp
		}
	} else {
		p.scope, err = s.resolveWriteScope(ctx, in.Project)
		if err != nil {
			return p, err
		}
	}
	if k == domain.KindComponent {
		// A component hangs directly off its project (schema CHECK).
		if p.scope.Project == nil {
			return p, invalid("a component needs a project")
		}
		p.scope.Component = nil
	}
	p.attrs, err = domain.NormalizeAttrs(k, in.Title, in.Attrs)
	if err != nil {
		return p, invalid("%v", err)
	}
	if p.attrs, err = domain.StampCommitment(k, p.attrs, s.now()); err != nil {
		return p, err
	}
	for _, l := range in.Links {
		t, err := domain.ParseEdgeType(l.Type)
		if err != nil {
			return p, invalid("links: %v", err)
		}
		to, err := uuid.Parse(l.ToID)
		if err != nil {
			return p, invalid("links: to_id %q is not a UUID", l.ToID)
		}
		p.links = append(p.links, domain.Link{Type: t, ToID: to})
	}
	p.tags = normalizeTags(in.Tags)
	return p, nil
}

// Remember stores a node as active right away (lore_remember).
func (s *Service) Remember(ctx context.Context, in WriteInput, by Actor) (WriteResult, error) {
	if in.UpdateOf != "" {
		return s.rememberUpdate(ctx, in, by)
	}
	p, err := s.prepare(ctx, in, nil)
	if err != nil {
		return WriteResult{}, err
	}
	var vec []float32
	if !in.Force {
		var cands []Candidate
		cands, vec, err = s.duplicates(ctx, p, in)
		if err != nil {
			return WriteResult{}, err
		}
		if len(cands) > 0 {
			return WriteResult{DuplicateCandidates: cands}, nil
		}
	}
	n, err := s.st.CreateNode(ctx, store.NewNode{
		Kind: p.kind, Title: strings.TrimSpace(in.Title), Summary: in.Summary, Body: in.Body, Status: domain.StatusActive,
		ProjectID: p.scope.ProjectID(), ComponentID: p.scope.ComponentID(), Tags: p.tags, Attrs: p.attrs,
		Confidence: in.Confidence, CreatedBy: string(by), Links: p.links, Reason: "remember",
	})
	if err != nil {
		return WriteResult{}, wrapStoreErr(err)
	}
	s.storeEmbedding(ctx, n, vec)
	return WriteResult{ID: &n.ID, Status: n.Status}, nil
}

// rememberUpdate applies a remember payload to an existing node (update_of).
func (s *Service) rememberUpdate(ctx context.Context, in WriteInput, by Actor) (WriteResult, error) {
	id, err := uuid.Parse(in.UpdateOf)
	if err != nil {
		return WriteResult{}, invalid("update_of %q is not a UUID", in.UpdateOf)
	}
	cur, err := s.st.GetNode(ctx, id)
	if err != nil {
		return WriteResult{}, wrapStoreErr(err)
	}
	p, err := s.prepare(ctx, in, &cur)
	if err != nil {
		return WriteResult{}, err
	}
	if p.kind != cur.Kind {
		return WriteResult{}, invalid("update_of %s: kind %s differs from existing kind %s", id, p.kind, cur.Kind)
	}
	n, err := s.st.UpdateNodeWithLinks(ctx, id, func(n domain.Node) (domain.Node, error) {
		if err := updatable(n); err != nil {
			return n, err
		}
		n.Title, n.Body, n.Attrs = strings.TrimSpace(in.Title), in.Body, p.attrs
		if strings.TrimSpace(in.Summary) != "" {
			n.Summary = in.Summary
		}
		if in.Tags != nil {
			n.Tags = p.tags
		}
		return n, nil
	}, "remember update_of", string(by), p.links)
	if err != nil {
		return WriteResult{}, wrapStoreErr(err)
	}
	return WriteResult{ID: &n.ID, Status: n.Status}, nil
}

// Propose stores a draft for the review queue (lore_propose). A likely
// duplicate of an active node becomes an update proposal (update_of).
func (s *Service) Propose(ctx context.Context, in WriteInput, by Actor) (WriteResult, error) {
	if strings.TrimSpace(in.Evidence) == "" {
		return WriteResult{}, invalid("evidence is required: quote the words that justify this proposal")
	}
	p, err := s.prepare(ctx, in, nil)
	if err != nil {
		return WriteResult{}, err
	}
	var updateOf *uuid.UUID
	var vec []float32
	if in.UpdateOf != "" {
		id, err := uuid.Parse(in.UpdateOf)
		if err != nil {
			return WriteResult{}, invalid("update_of %q is not a UUID", in.UpdateOf)
		}
		if _, err := s.st.GetNode(ctx, id); err != nil {
			return WriteResult{}, wrapStoreErr(err)
		}
		updateOf = &id
	} else if !in.Force {
		var cands []Candidate
		cands, vec, err = s.duplicates(ctx, p, in)
		if err != nil {
			return WriteResult{}, err
		}
		if len(cands) > 0 {
			updateOf = &cands[0].ID
		}
	}
	n, err := s.st.CreateNode(ctx, store.NewNode{
		Kind: p.kind, Title: strings.TrimSpace(in.Title), Summary: in.Summary, Body: in.Body, Status: domain.StatusDraft,
		ProjectID: p.scope.ProjectID(), ComponentID: p.scope.ComponentID(), Tags: p.tags, Attrs: p.attrs,
		Confidence: in.Confidence, Evidence: strings.TrimSpace(in.Evidence), UpdateOf: updateOf,
		CreatedBy: string(by), Links: p.links, Reason: "propose",
	})
	if err != nil {
		return WriteResult{}, wrapStoreErr(err)
	}
	s.storeEmbedding(ctx, n, vec)
	return WriteResult{ID: &n.ID, Status: n.Status}, nil
}

// Patch is the lore_update payload. Attrs is merged key by key into the
// current attrs (a null value removes a key) and re-validated.
type Patch struct {
	Title   *string         `json:"title,omitempty"`
	Summary *string         `json:"summary,omitempty"`
	Body    *string         `json:"body,omitempty"`
	Tags    *[]string       `json:"tags,omitempty"`
	Attrs   json.RawMessage `json:"attrs,omitempty"`
	Status  *string         `json:"status,omitempty"`
}

// DecodePatch parses a patch strictly so that typos are reported.
func DecodePatch(raw json.RawMessage) (Patch, error) {
	var p Patch
	if len(bytes.TrimSpace(raw)) == 0 {
		return p, invalid("patch is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, invalid("patch: %v (allowed fields: title, summary, body, tags, attrs, status)", err)
	}
	return p, nil
}

// Update applies a patch and records a new version (lore_update).
func (s *Service) Update(ctx context.Context, id uuid.UUID, p Patch, reason string, by Actor) (domain.Node, error) {
	return s.UpdateVersion(ctx, id, p, reason, 0, by)
}

// UpdateVersion is Update that fails with a version conflict when the node
// is no longer at version expected (0 = no check; REST expected_version).
func (s *Service) UpdateVersion(ctx context.Context, id uuid.UUID, p Patch, reason string, expected int, by Actor) (domain.Node, error) {
	return s.updateWithLinks(ctx, id, p, reason, expected, by, nil)
}

func (s *Service) updateWithLinks(ctx context.Context, id uuid.UUID, p Patch, reason string, expected int, by Actor, links []domain.Link) (domain.Node, error) {
	if strings.TrimSpace(reason) == "" {
		return domain.Node{}, invalid("reason is required")
	}
	if p.Title == nil && p.Summary == nil && p.Body == nil && p.Tags == nil && p.Attrs == nil && p.Status == nil {
		return domain.Node{}, invalid("patch changes nothing; allowed fields: title, summary, body, tags, attrs, status")
	}
	if p.Summary != nil {
		if err := checkSummary(*p.Summary); err != nil {
			return domain.Node{}, err
		}
	}
	n, err := s.st.UpdateNodeWithLinks(ctx, id, func(n domain.Node) (domain.Node, error) {
		if err := store.CheckVersion(n, expected); err != nil {
			return n, err
		}
		if n.Kind.IsServiceKind() {
			return n, invalid("%s nodes are managed by ingest and cannot be updated", n.Kind)
		}
		if p.Status != nil {
			next, err := statusTransition(n.Status, domain.Status(*p.Status))
			if err != nil {
				return n, err
			}
			n.Status = next
		} else if err := updatable(n); err != nil {
			return n, err
		}
		if p.Title != nil {
			if strings.TrimSpace(*p.Title) == "" {
				return n, invalid("title must not be empty")
			}
			n.Title = strings.TrimSpace(*p.Title)
		}
		if p.Body != nil {
			n.Body = *p.Body
		}
		if p.Summary != nil {
			// An empty summary goes back to the derived one.
			n.Summary = strings.TrimSpace(*p.Summary)
		}
		if p.Tags != nil {
			n.Tags = normalizeTags(*p.Tags)
		}
		if p.Attrs != nil {
			merged, err := mergeAttrs(n.Attrs, p.Attrs)
			if err != nil {
				return n, err
			}
			n.Attrs, err = domain.NormalizeAttrs(n.Kind, n.Title, merged)
			if err != nil {
				return n, invalid("%v", err)
			}
			if n.Attrs, err = domain.StampCommitment(n.Kind, n.Attrs, s.now()); err != nil {
				return n, err
			}
		}
		return n, nil
	}, strings.TrimSpace(reason), string(by), links)
	return n, wrapStoreErr(err)
}

// Supersede replaces an active node with a new one (lore_supersede). The new
// node inherits kind and project from the old one unless given.
func (s *Service) Supersede(ctx context.Context, oldID uuid.UUID, in WriteInput, reason string, by Actor) (domain.Node, error) {
	return s.SupersedeVersion(ctx, oldID, in, reason, 0, by)
}

// SupersedeVersion is Supersede with an optimistic check of the old node's
// version (0 = no check; REST expected_version).
func (s *Service) SupersedeVersion(ctx context.Context, oldID uuid.UUID, in WriteInput, reason string, expected int, by Actor) (domain.Node, error) {
	if strings.TrimSpace(reason) == "" {
		return domain.Node{}, invalid("reason is required")
	}
	old, err := s.st.GetNode(ctx, oldID)
	if err != nil {
		return domain.Node{}, wrapStoreErr(err)
	}
	if old.Status != domain.StatusActive {
		return domain.Node{}, tagged(invalid("node %s is %s; only active nodes can be superseded", oldID, old.Status), ErrConflict)
	}
	if err := store.CheckVersion(old, expected); err != nil {
		return domain.Node{}, wrapStoreErr(err)
	}
	p, err := s.prepare(ctx, in, &old)
	if err != nil {
		return domain.Node{}, err
	}
	n, err := s.st.SupersedeVersion(ctx, oldID, expected, store.NewNode{
		Kind: p.kind, Title: strings.TrimSpace(in.Title), Summary: in.Summary, Body: in.Body,
		ProjectID: p.scope.ProjectID(), ComponentID: p.scope.ComponentID(), Tags: p.tags, Attrs: p.attrs,
		Confidence: in.Confidence, CreatedBy: string(by), Links: p.links,
	}, strings.TrimSpace(reason))
	return n, wrapStoreErr(err)
}

// duplicates returns active nodes of the same kind and project that look
// like the node being written: cosine ≥ 0.92 first, then trigram-similar
// titles. It also returns the new node's embedding (nil when Ollama is
// unavailable), which the caller stores to spare the worker a round trip.
func (s *Service) duplicates(ctx context.Context, p prepared, in WriteInput) ([]Candidate, []float32, error) {
	title := strings.TrimSpace(in.Title)
	sim, vec, err := s.search.Duplicates(ctx, p.kind, p.scope.ProjectID(), embed.Text(title, in.Body, p.attrs))
	if err != nil {
		return nil, nil, err
	}
	nodes, err := s.st.SimilarTitles(ctx, p.kind, p.scope.ProjectID(), title, titleDupSimilarity)
	if err != nil {
		return nil, nil, err
	}
	var out []Candidate
	seen := map[uuid.UUID]bool{}
	add := func(n domain.Node) {
		if !seen[n.ID] {
			seen[n.ID] = true
			out = append(out, Candidate{ID: n.ID, Kind: n.Kind, Title: n.Title, Status: n.Status})
		}
	}
	for _, m := range sim {
		add(m.Node)
	}
	for _, n := range nodes {
		add(n)
	}
	return out, vec, nil
}

// storeEmbedding saves the vector computed for dedup on the new node. It is
// best effort: on any problem the node stays pending for the worker.
func (s *Service) storeEmbedding(ctx context.Context, n domain.Node, vec []float32) {
	if vec != nil {
		_, _ = s.st.SetEmbedding(ctx, n.ID, n.Version, vec)
	}
}

// checkSummary rejects summaries over the L0 limit instead of clipping
// them silently: the author should choose the words.
func checkSummary(s string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(s)); n > domain.MaxSummaryRunes {
		return invalid("summary is %d characters; keep it to one line of at most %d", n, domain.MaxSummaryRunes)
	}
	if strings.ContainsAny(strings.TrimSpace(s), "\n\r") {
		return invalid("summary must be a single line")
	}
	return nil
}

func updatable(n domain.Node) error {
	switch n.Status {
	case domain.StatusSuperseded:
		return invalid("node %s is superseded; update its replacement instead (see its supersedes edge)", n.ID)
	case domain.StatusRejected:
		return invalid("node %s was rejected in review and cannot be updated", n.ID)
	}
	return nil
}

// statusTransition allows archiving and un-archiving only; supersede and
// review have their own operations.
func statusTransition(from, to domain.Status) (domain.Status, error) {
	if from == to {
		return to, nil
	}
	switch {
	case from == domain.StatusActive && to == domain.StatusArchived,
		from == domain.StatusArchived && to == domain.StatusActive:
		return to, nil
	}
	return from, invalid("status change %s → %s is not allowed via update (only active ↔ archived; use supersede or review)", from, to)
}

func mergeAttrs(cur, patch json.RawMessage) (json.RawMessage, error) {
	base := map[string]json.RawMessage{}
	if len(cur) > 0 {
		if err := json.Unmarshal(cur, &base); err != nil {
			return nil, fmt.Errorf("decode current attrs: %w", err)
		}
	}
	var p map[string]json.RawMessage
	if err := json.Unmarshal(patch, &p); err != nil {
		return nil, invalid("patch.attrs must be an object: %v", err)
	}
	for k, v := range p {
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			delete(base, k)
			continue
		}
		base[k] = v
	}
	out, err := json.Marshal(base)
	if err != nil {
		return nil, fmt.Errorf("encode attrs: %w", err)
	}
	return out, nil
}

func normalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func kindList(ks []domain.Kind) string {
	s := make([]string, len(ks))
	for i, k := range ks {
		s[i] = string(k)
	}
	return strings.Join(s, ", ")
}

// wrapStoreErr turns store sentinel errors into caller-facing messages. All
// of them stay ErrInvalid (MCP shows them as tool errors); not-found and
// conflict errors are tagged so that REST can answer 404 and 409.
func wrapStoreErr(err error) error {
	var vc *store.VersionConflictError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &vc):
		return tagged(fmt.Errorf("%w: %w", ErrInvalid, vc), ErrConflict)
	case errors.Is(err, store.ErrNotFound):
		return tagged(fmt.Errorf("%w: %v (check the id with lore_search)", ErrInvalid, err), ErrNotFound)
	case errors.Is(err, store.ErrNotActive), errors.Is(err, store.ErrConflict):
		return tagged(fmt.Errorf("%w: %v", ErrInvalid, err), ErrConflict)
	}
	return err
}
