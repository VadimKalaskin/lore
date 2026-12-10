package store

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

func toNode(r dbq.NodeRow) domain.Node {
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	return domain.Node{
		ID: r.ID, Kind: domain.Kind(r.Kind), Title: r.Title, Summary: r.Summary, Body: r.Body, Status: domain.Status(r.Status),
		ProjectID: r.ProjectID, ComponentID: r.ComponentID, Tags: tags, Attrs: r.Attrs,
		Confidence: r.Confidence, Evidence: r.Evidence, UpdateOf: r.UpdateOf, CreatedBy: r.CreatedBy,
		Version: int(r.Version), ValidFrom: r.ValidFrom, ValidTo: r.ValidTo,
		EmbeddingStatus: r.EmbeddingStatus, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func toNodes(rows []dbq.NodeRow) []domain.Node {
	out := make([]domain.Node, len(rows))
	for i, r := range rows {
		out[i] = toNode(r)
	}
	return out
}

func toEdge(e dbq.Edge) domain.Edge {
	return domain.Edge{
		ID: e.ID, Type: domain.EdgeType(e.Type), FromID: e.FromID, ToID: e.ToID,
		Attrs: e.Attrs, CreatedBy: e.CreatedBy, CreatedAt: e.CreatedAt,
	}
}

func sortByOrder(nodes []domain.Node, order map[uuid.UUID]int) {
	slices.SortFunc(nodes, func(a, b domain.Node) int { return order[a.ID] - order[b.ID] })
}

// ProjectBySlug returns the project node with attrs.slug = slug.
func (s *Store) ProjectBySlug(ctx context.Context, slug string) (domain.Node, error) {
	r, err := s.q.GetProjectBySlug(ctx, slug)
	if err != nil {
		return domain.Node{}, mapErr("project "+slug, err)
	}
	return toNode(r), nil
}

// Projects returns all project nodes ordered by slug.
func (s *Store) Projects(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.q.ListProjects(ctx)
	if err != nil {
		return nil, mapErr("list projects", err)
	}
	return toNodes(rows), nil
}

// Components returns all component nodes.
func (s *Store) Components(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.q.ListComponents(ctx)
	if err != nil {
		return nil, mapErr("list components", err)
	}
	return toNodes(rows), nil
}

// ComponentByPath returns a component of a project by its relative path.
func (s *Store) ComponentByPath(ctx context.Context, projectID uuid.UUID, path string) (domain.Node, error) {
	r, err := s.q.GetComponentByPath(ctx, dbq.GetComponentByPathParams{ProjectID: &projectID, Path: path})
	if err != nil {
		return domain.Node{}, mapErr("component "+path, err)
	}
	return toNode(r), nil
}

// SourceByURI returns a source node by attrs.uri.
func (s *Store) SourceByURI(ctx context.Context, uri string) (domain.Node, error) {
	r, err := s.q.GetSourceByURI(ctx, uri)
	if err != nil {
		return domain.Node{}, mapErr("source "+uri, err)
	}
	return toNode(r), nil
}

// ActiveConventions returns global conventions plus those of projectID
// (nil = global only), decoded for resolution.
func (s *Store) ActiveConventions(ctx context.Context, projectID *uuid.UUID) ([]domain.Convention, error) {
	// A nil project compares as NULL in SQL, which leaves global conventions only.
	rows, err := s.q.ListActiveConventions(ctx, projectID)
	if err != nil {
		return nil, mapErr("list conventions", err)
	}
	return decodeConventions(rows)
}

// AllActiveConventions returns every active convention (for conflict scans).
func (s *Store) AllActiveConventions(ctx context.Context) ([]domain.Convention, error) {
	rows, err := s.q.ListAllActiveConventions(ctx)
	if err != nil {
		return nil, mapErr("list conventions", err)
	}
	return decodeConventions(rows)
}

func decodeConventions(rows []dbq.NodeRow) ([]domain.Convention, error) {
	out := make([]domain.Convention, 0, len(rows))
	for _, r := range rows {
		a, err := domain.DecodeConvention(r.Attrs)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.Convention{Node: toNode(r), Attrs: a})
	}
	return out, nil
}

// SimilarTitles returns active nodes of the same kind and project whose
// titles are trigram-similar to title.
func (s *Store) SimilarTitles(ctx context.Context, kind domain.Kind, projectID *uuid.UUID, title string, minSim float32) ([]domain.Node, error) {
	rows, err := s.q.FindSimilarTitles(ctx, dbq.FindSimilarTitlesParams{
		Kind: string(kind), ProjectID: projectID, Title: title, MinSimilarity: minSim,
	})
	if err != nil {
		return nil, mapErr("similar titles", err)
	}
	return toNodes(rows), nil
}

// Scoped returns active nodes of kinds visible from projectID (own, global,
// and `affects`-linked), created at or after since, newest first.
func (s *Store) Scoped(ctx context.Context, kinds []domain.Kind, projectID *uuid.UUID, since time.Time, limit int) ([]domain.Node, error) {
	ks := make([]string, len(kinds))
	for i, k := range kinds {
		ks[i] = string(k)
	}
	rows, err := s.q.ListScoped(ctx, dbq.ListScopedParams{Kinds: ks, ProjectID: projectID, Since: since, Lim: int32(limit)})
	if err != nil {
		return nil, mapErr("list scoped", err)
	}
	return toNodes(rows), nil
}

// AffectingProject returns the subset of ids with an `affects` edge to the
// project or one of its components.
func (s *Store) AffectingProject(ctx context.Context, ids []uuid.UUID, projectID uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := s.q.AffectedProjectNodes(ctx, dbq.AffectedProjectNodesParams{Ids: ids, ProjectID: projectID})
	if err != nil {
		return nil, mapErr("affected nodes", err)
	}
	out := make(map[uuid.UUID]bool, len(rows))
	for _, id := range rows {
		out[id] = true
	}
	return out, nil
}
