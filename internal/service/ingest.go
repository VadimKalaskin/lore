package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/store"
)

// SourceInput describes a source without stored text (a session transcript:
// only uri and hash are kept).
type SourceInput struct {
	URI        string
	Hash       string
	SourceType string // file, session, claude_mem, manual
	Title      string
	Body       string
	Project    string // slug or path; "" = global
	Actor      string
}

// RecordSource creates or updates the source node with uri. It reports
// whether the stored hash already matched (nothing changed).
func (s *Service) RecordSource(ctx context.Context, in SourceInput) (domain.Node, bool, error) {
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return domain.Node{}, false, err
	}
	attrs, err := json.Marshal(domain.SourceAttrs{URI: in.URI, ContentHash: in.Hash, SourceType: in.SourceType})
	if err != nil {
		return domain.Node{}, false, fmt.Errorf("encode source attrs: %w", err)
	}
	attrs, err = domain.NormalizeAttrs(domain.KindSource, in.Title, attrs)
	if err != nil {
		return domain.Node{}, false, err
	}
	cur, err := s.st.SourceByURI(ctx, in.URI)
	if errors.Is(err, store.ErrNotFound) {
		n, err := s.st.CreateNode(ctx, store.NewNode{
			Kind: domain.KindSource, Title: in.Title, Body: in.Body, ProjectID: sc.ProjectID(),
			ComponentID: sc.ComponentID(), Attrs: attrs, CreatedBy: in.Actor, Reason: "import " + in.URI,
		})
		return n, false, err
	}
	if err != nil {
		return domain.Node{}, false, err
	}
	var a domain.SourceAttrs
	_ = json.Unmarshal(cur.Attrs, &a)
	if a.ContentHash == in.Hash {
		return cur, true, nil
	}
	n, err := s.st.UpdateNode(ctx, cur.ID, func(n domain.Node) (domain.Node, error) {
		n.Title, n.Body, n.Attrs, n.Status = in.Title, in.Body, attrs, domain.StatusActive
		return n, nil
	}, "content changed", in.Actor)
	return n, false, err
}

// EvidenceHash is the key used to recognise a quote that was proposed
// before: sha256 of the normalised quote.
func EvidenceHash(quote string) string {
	sum := sha256.Sum256([]byte(extract.NormalizeQuote(quote)))
	return hex.EncodeToString(sum[:])
}

// ProposeResult counts what happened to extracted drafts.
type ProposeResult struct {
	Created  int `json:"created"`
	Updates  int `json:"updates"` // created as update proposals (update_of)
	Repeated int `json:"repeated"`
	Invalid  int `json:"invalid"`
}

// ProposeDrafts stores extracted drafts in the review queue, each linked
// derived_from → source. A quote that was ever proposed (pending, approved,
// rejected or merged) is skipped, so rejected drafts never come back and
// re-running a source creates no duplicates (ADR-0004). A duplicate of an active node
// becomes an update proposal (Propose).
func (s *Service) ProposeDrafts(ctx context.Context, source domain.Node, project string, drafts []extract.Draft, by Actor) (ProposeResult, error) {
	var res ProposeResult
	if len(drafts) == 0 {
		return res, nil
	}
	known, err := s.st.Evidence(ctx)
	if err != nil {
		return res, err
	}
	var projectID *uuid.UUID
	if sc, err := s.ResolveScope(ctx, project); err == nil {
		projectID = sc.ProjectID()
	}
	// A rejected quote is never proposed again anywhere; any other quote is
	// skipped within the same project (the same rule may legitimately be
	// proposed for two projects).
	seen := make(map[string]bool, 2*len(known))
	for _, q := range known {
		if q.Status == domain.StatusRejected {
			seen[EvidenceHash(q.Evidence)] = true
		}
		seen[quoteKey(q.Evidence, q.ProjectID)] = true
	}
	for _, d := range drafts {
		// Promises are personal, not project knowledge: drafts of them are
		// global like the ones recorded by hand (ADR-0006).
		dProject, dProjectID := project, projectID
		if d.Kind == domain.KindCommitment {
			dProject, dProjectID = "", nil
		}
		key := quoteKey(d.Evidence, dProjectID)
		if seen[EvidenceHash(d.Evidence)] || seen[key] {
			res.Repeated++
			continue
		}
		seen[key] = true
		conf := d.Confidence
		in := WriteInput{
			Kind: string(d.Kind), Title: d.Title, Summary: d.Summary, Body: d.Body, Project: dProject, Attrs: d.Attrs, Tags: d.Tags,
			Evidence: d.Evidence, Confidence: &conf,
			Links: []LinkInput{{Type: string(domain.EdgeDerivedFrom), ToID: source.ID.String()}},
		}
		r, err := s.Propose(ctx, in, by)
		if errors.Is(err, ErrInvalid) && len(d.Attrs) > 0 {
			// The model filled attrs the schema allows but the domain does
			// not (e.g. a bad date); keep the draft with defaults instead.
			in.Attrs = fallbackAttrs(d.Kind, d.Attrs)
			r, err = s.Propose(ctx, in, by)
		}
		if errors.Is(err, ErrInvalid) {
			res.Invalid++
			continue
		}
		if err != nil {
			return res, err
		}
		res.Created++
		if r.ID != nil {
			if n, err := s.st.GetNode(ctx, *r.ID); err == nil && n.UpdateOf != nil {
				res.Updates++
			}
		}
	}
	return res, nil
}

func quoteKey(quote string, projectID *uuid.UUID) string {
	p := "global"
	if projectID != nil {
		p = projectID.String()
	}
	return p + ":" + EvidenceHash(quote)
}

func fallbackAttrs(k domain.Kind, attrs json.RawMessage) json.RawMessage {
	switch k {
	case domain.KindConvention:
		return json.RawMessage(`{"category":"other"}`)
	case domain.KindCommitment:
		// Keep who and which way; drop the rest (typically a bad due date).
		var a domain.CommitmentAttrs
		_ = json.Unmarshal(attrs, &a)
		out, _ := json.Marshal(map[string]string{"counterparty": a.Counterparty, "direction": a.Direction, "origin": a.Origin})
		return out
	}
	return nil
}

// ExtractCursor is the sync_state key that remembers which content hash of
// a source was last sent through the extractor.
func ExtractCursor(uri string) string { return "extract:" + uri }

// ProjectRefOf returns the project slug of a node's scope ("" = global).
func (s *Service) ProjectRefOf(ctx context.Context, n domain.Node) string {
	if n.ProjectID == nil {
		return ""
	}
	p, err := s.st.GetNode(ctx, *n.ProjectID)
	if err != nil {
		return ""
	}
	var a domain.ProjectAttrs
	_ = json.Unmarshal(p.Attrs, &a)
	return a.Slug
}

// slugOf is ProjectRefOf for an id that may be nil.
func (s *Service) slugOf(ctx context.Context, id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return s.ProjectRefOf(ctx, domain.Node{ProjectID: id})
}
