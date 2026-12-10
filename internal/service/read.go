package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
)

// Limits on graph reads.
const (
	MaxNeighborDepth = 3
	// MaxGraphDepth bounds the UI graph (GET /graph), stricter than MCP.
	MaxGraphDepth  = 2
	MaxGraphNodes  = 500
	MaxSearchLimit = 50
)

// Peer is a compact view of the node on the other end of an edge.
type Peer struct {
	ID     uuid.UUID     `json:"id"`
	Kind   domain.Kind   `json:"kind"`
	Title  string        `json:"title"`
	Status domain.Status `json:"status"`
}

// EdgeView is an edge as seen from one node.
type EdgeView struct {
	domain.Edge
	Direction string `json:"direction"` // "out" or "in"
	Peer      *Peer  `json:"peer,omitempty"`
}

// NodeView is the lore_get payload.
type NodeView struct {
	Node    domain.Node      `json:"node"`
	Project *string          `json:"project"`
	Edges   []EdgeView       `json:"edges,omitempty"`
	History []domain.Version `json:"history,omitempty"`
}

// Get returns a node with optional edges and history (lore_get).
func (s *Service) Get(ctx context.Context, id uuid.UUID, withEdges, withHistory bool) (NodeView, error) {
	n, err := s.st.GetNode(ctx, id)
	if err != nil {
		return NodeView{}, wrapStoreErr(err)
	}
	v := NodeView{Node: n}
	if n.ProjectID != nil {
		if p, err := s.st.GetNode(ctx, *n.ProjectID); err == nil {
			var a domain.ProjectAttrs
			_ = json.Unmarshal(p.Attrs, &a)
			v.Project = &a.Slug
		}
	}
	if withEdges {
		edges, err := s.st.Edges(ctx, n)
		if err != nil {
			return NodeView{}, err
		}
		peerIDs := make([]uuid.UUID, 0, len(edges))
		for _, e := range edges {
			peerIDs = append(peerIDs, otherEnd(e, id))
		}
		peers, err := s.st.GetNodes(ctx, peerIDs)
		if err != nil {
			return NodeView{}, err
		}
		byID := make(map[uuid.UUID]domain.Node, len(peers))
		for _, p := range peers {
			byID[p.ID] = p
		}
		v.Edges = make([]EdgeView, 0, len(edges))
		for _, e := range edges {
			ev := EdgeView{Edge: e, Direction: "out"}
			if e.ToID == id {
				ev.Direction = "in"
			}
			if p, ok := byID[otherEnd(e, id)]; ok {
				ev.Peer = &Peer{ID: p.ID, Kind: p.Kind, Title: p.Title, Status: p.Status}
			}
			v.Edges = append(v.Edges, ev)
		}
	}
	if withHistory {
		v.History, err = s.st.History(ctx, id)
		if err != nil {
			return NodeView{}, err
		}
	}
	return v, nil
}

func otherEnd(e domain.Edge, id uuid.UUID) uuid.UUID {
	if e.FromID == id {
		return e.ToID
	}
	return e.FromID
}

// GraphNode is a compact node in a subgraph.
type GraphNode struct {
	ID          uuid.UUID     `json:"id"`
	Kind        domain.Kind   `json:"kind"`
	Title       string        `json:"title"`
	Status      domain.Status `json:"status"`
	ProjectID   *uuid.UUID    `json:"project_id"`
	ComponentID *uuid.UUID    `json:"component_id"`
}

// Graph is the lore_neighbors payload.
type Graph struct {
	Nodes     []GraphNode   `json:"nodes"`
	Edges     []domain.Edge `json:"edges"`
	Truncated bool          `json:"truncated"`
}

// Neighbors returns the subgraph around id (lore_neighbors).
func (s *Service) Neighbors(ctx context.Context, id uuid.UUID, edgeTypes []string, depth int) (Graph, error) {
	if depth <= 0 {
		depth = 1
	}
	if depth > MaxNeighborDepth {
		return Graph{}, invalid("depth %d exceeds the maximum of %d", depth, MaxNeighborDepth)
	}
	types := make([]domain.EdgeType, 0, len(edgeTypes))
	for _, t := range edgeTypes {
		et, err := domain.ParseEdgeType(t)
		if err != nil {
			return Graph{}, invalid("%v", err)
		}
		types = append(types, et)
	}
	g, err := s.st.Neighbors(ctx, id, types, depth, MaxGraphNodes+1)
	if err != nil {
		return Graph{}, wrapStoreErr(err)
	}
	out := Graph{Nodes: make([]GraphNode, 0, len(g.Nodes)), Edges: g.Edges}
	if len(g.Nodes) > MaxGraphNodes {
		out.Truncated = true
		g.Nodes = g.Nodes[:MaxGraphNodes]
	}
	kept := make(map[uuid.UUID]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		kept[n.ID] = true
		out.Nodes = append(out.Nodes, GraphNode{
			ID: n.ID, Kind: n.Kind, Title: n.Title, Status: n.Status, ProjectID: n.ProjectID, ComponentID: n.ComponentID,
		})
	}
	if out.Truncated {
		edges := out.Edges[:0]
		for _, e := range out.Edges {
			if kept[e.FromID] && kept[e.ToID] {
				edges = append(edges, e)
			}
		}
		out.Edges = edges
	}
	return out, nil
}

// SearchInput is the lore_search payload.
type SearchInput struct {
	Query           string
	Project         string
	Kinds           []string
	IncludeInactive bool
	// REST-only filters (docs/api.md).
	Statuses    []string
	ProjectOnly bool
	Since       time.Time
	Limit       int
}

// Search runs a knowledge search (lore_search).
func (s *Service) Search(ctx context.Context, in SearchInput) (search.Result, error) {
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return search.Result{}, err
	}
	kinds := make([]domain.Kind, 0, len(in.Kinds))
	for _, k := range in.Kinds {
		kind, err := domain.ParseKind(k)
		if err != nil {
			return search.Result{}, invalid("%v", err)
		}
		kinds = append(kinds, kind)
	}
	if in.Limit <= 0 {
		in.Limit = 10
	}
	if in.Limit > MaxSearchLimit {
		in.Limit = MaxSearchLimit
	}
	statuses, err := parseStatuses(in.Statuses, domain.StatusActive, domain.StatusSuperseded, domain.StatusArchived)
	if err != nil {
		return search.Result{}, err
	}
	return s.search.Search(ctx, search.Query{
		Text: in.Query, ProjectID: sc.ProjectID(), Kinds: kinds, IncludeInactive: in.IncludeInactive,
		Statuses: statuses, ProjectOnly: in.ProjectOnly, Since: in.Since, Limit: in.Limit,
	})
}

// ConventionView is one resolved convention in lore_conventions output.
type ConventionView struct {
	ID             uuid.UUID       `json:"id"`
	Title          string          `json:"title"`
	Rule           string          `json:"rule"`
	Category       domain.Category `json:"category"`
	Enforcement    string          `json:"enforcement"`
	Level          domain.Level    `json:"level"`
	Key            string          `json:"key,omitempty"`
	AppliesToPaths []string        `json:"applies_to_paths,omitempty"`
	Conditional    bool            `json:"conditional,omitempty"`
	Overrides      []uuid.UUID     `json:"overrides,omitempty"`
	Rationale      string          `json:"rationale,omitempty"`
}

// ConventionsResult is the lore_conventions payload.
type ConventionsResult struct {
	Project     *string           `json:"project"`
	Component   *string           `json:"component"`
	Path        string            `json:"path,omitempty"`
	Conventions []ConventionView  `json:"conventions"`
	Conflicts   []domain.Conflict `json:"conflicts,omitempty"`
}

// Conventions resolves the conventions in effect (lore_conventions).
// category filters the output after resolution, so overrides still apply.
func (s *Service) Conventions(ctx context.Context, project, category, path string) (ConventionsResult, error) {
	sc, err := s.ResolveScope(ctx, project)
	if err != nil {
		return ConventionsResult{}, err
	}
	if category != "" && !isCategory(category) {
		return ConventionsResult{}, invalid("category %q is invalid; one of: %s", category, categoryList())
	}
	res, rel, err := s.resolve(ctx, sc, path)
	if err != nil {
		return ConventionsResult{}, err
	}
	out := ConventionsResult{Path: rel, Conventions: []ConventionView{}}
	if slug := sc.Slug(); slug != "" {
		out.Project = &slug
	}
	if cp := sc.ComponentPath(); cp != "" {
		out.Component = &cp
	}
	for _, c := range res.Conventions {
		if category != "" && string(c.Attrs.Category) != category {
			continue
		}
		out.Conventions = append(out.Conventions, conventionView(c))
	}
	for _, cf := range res.Conflicts {
		if category == "" || string(cf.Category) == category {
			out.Conflicts = append(out.Conflicts, cf)
		}
	}
	return out, nil
}

func (s *Service) resolve(ctx context.Context, sc Scope, path string) (domain.Resolution, string, error) {
	rel := ""
	if path != "" {
		var err error
		rel, err = sc.RelativeTo(path)
		if err != nil {
			return domain.Resolution{}, "", err
		}
	}
	convs, err := s.st.ActiveConventions(ctx, sc.ProjectID())
	if err != nil {
		return domain.Resolution{}, "", err
	}
	res := domain.ResolveConventions(convs, domain.Scope{
		ProjectID: sc.ProjectID(), ComponentID: sc.ComponentID(), Path: rel,
	})
	return res, rel, nil
}

func conventionView(c domain.ResolvedConvention) ConventionView {
	return ConventionView{
		ID: c.Node.ID, Title: c.Node.Title, Rule: c.Attrs.Rule, Category: c.Attrs.Category,
		Enforcement: c.Attrs.Enforcement, Level: c.Level, Key: c.Attrs.Key, AppliesToPaths: c.Attrs.AppliesToPaths,
		Conditional: c.Conditional, Overrides: c.Overrides, Rationale: c.Attrs.Rationale,
	}
}

// ConventionConflicts scans every active convention for same-level clashes.
func (s *Service) ConventionConflicts(ctx context.Context) ([]domain.Conflict, error) {
	convs, err := s.st.AllActiveConventions(ctx)
	if err != nil {
		return nil, err
	}
	return domain.FindConflicts(convs), nil
}

func isCategory(c string) bool {
	for _, k := range domain.Categories {
		if string(k) == c {
			return true
		}
	}
	return false
}

func categoryList() string {
	s := ""
	for i, c := range domain.Categories {
		if i > 0 {
			s += ", "
		}
		s += string(c)
	}
	return s
}
