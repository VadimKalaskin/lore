package service

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store"
)

// GraphInput is GET /api/v1/graph (docs/api.md).
type GraphInput struct {
	Focus         string
	Project       string
	Depth         int
	Kinds         []string
	EdgeTypes     []string
	Statuses      []string
	IncludeGlobal bool
	Limit         int
}

// UIGraphNode is a graph node with REST additions.
type UIGraphNode struct {
	ID              uuid.UUID     `json:"id"`
	Kind            domain.Kind   `json:"kind"`
	Title           string        `json:"title"`
	Status          domain.Status `json:"status"`
	ProjectID       *uuid.UUID    `json:"project_id"`
	ComponentID     *uuid.UUID    `json:"component_id"`
	Project         *string       `json:"project"`
	Hop             int           `json:"hop"`
	Degree          int           `json:"degree"`
	HiddenNeighbors int           `json:"hidden_neighbors"`
}

// UIGraph is the ego network around a focus node.
type UIGraph struct {
	Focus     uuid.UUID     `json:"focus"`
	Depth     int           `json:"depth"`
	Nodes     []UIGraphNode `json:"nodes"`
	Edges     []domain.Edge `json:"edges"`
	Truncated bool          `json:"truncated"`
}

// kindPriority decides which nodes survive the node cap (lower first).
var kindPriority = []domain.Kind{
	domain.KindProject, domain.KindComponent, domain.KindDecision, domain.KindConvention, domain.KindChange,
	domain.KindPlan, domain.KindNote, domain.KindTerm, domain.KindTicket, domain.KindCommit, domain.KindSource,
}

// Knowledge kinds that include_global=false hides from a project graph.
var globalKnowledgeKinds = []domain.Kind{
	domain.KindDecision, domain.KindConvention, domain.KindPlan, domain.KindChange, domain.KindNote, domain.KindTerm,
}

// maxGraphCandidates bounds each expansion query; the walk keeps at most
// this many nodes before ranking them down to the limit.
const maxGraphCandidates = 5000

type graphNode struct {
	row store.GraphRow
	hop int
}

// GraphView returns the ego network of a node or project (never the whole
// database): a breadth-first walk over stored edges and virtual belongs_to
// edges in both directions that only passes through nodes matching the
// kind and status filters.
func (s *Service) GraphView(ctx context.Context, in GraphInput) (UIGraph, error) {
	if (in.Focus == "") == (in.Project == "") {
		return UIGraph{}, invalid("pass exactly one of focus (node id) or project (slug or path)")
	}
	if in.Depth == 0 {
		in.Depth = 1
	}
	if in.Depth < 1 || in.Depth > MaxGraphDepth {
		return UIGraph{}, tagField(invalid("depth %d is out of range 1..%d", in.Depth, MaxGraphDepth), "depth")
	}
	if in.Limit == 0 {
		in.Limit = MaxGraphNodes
	}
	if in.Limit < 1 || in.Limit > MaxGraphNodes {
		return UIGraph{}, tagField(invalid("limit %d is out of range 1..%d", in.Limit, MaxGraphNodes), "limit")
	}
	kinds := defaultKinds()
	var err error
	if len(in.Kinds) > 0 {
		if kinds, err = parseKinds(in.Kinds); err != nil {
			return UIGraph{}, err
		}
	}
	statuses := []domain.Status{domain.StatusActive, domain.StatusSuperseded}
	if len(in.Statuses) > 0 {
		if statuses, err = parseStatuses(in.Statuses, domain.StatusActive, domain.StatusSuperseded, domain.StatusArchived); err != nil {
			return UIGraph{}, err
		}
	}
	var edgeTypes []domain.EdgeType
	for _, t := range in.EdgeTypes {
		et, err := domain.ParseEdgeType(t)
		if err != nil {
			return UIGraph{}, tagField(invalid("%v", err), "edge_types")
		}
		edgeTypes = append(edgeTypes, et)
	}
	withBelongs := len(edgeTypes) == 0 || slices.Contains(edgeTypes, domain.EdgeBelongsTo)
	walkStored := len(edgeTypes) == 0 || slices.ContainsFunc(edgeTypes, func(t domain.EdgeType) bool { return t != domain.EdgeBelongsTo })

	focus, err := s.graphFocus(ctx, in)
	if err != nil {
		return UIGraph{}, err
	}
	rows, err := s.st.GraphRows(ctx, []uuid.UUID{focus})
	if err != nil {
		return UIGraph{}, err
	}
	if len(rows) == 0 {
		return UIGraph{}, tagged(invalid("node %s not found (check the id with lore_search)", focus), ErrNotFound)
	}
	keep := func(r store.GraphRow) bool {
		if !slices.Contains(kinds, domain.Kind(r.Kind)) || !slices.Contains(statuses, domain.Status(r.Status)) {
			return false
		}
		if in.Project != "" && !in.IncludeGlobal && r.ProjectID == nil && slices.Contains(globalKnowledgeKinds, domain.Kind(r.Kind)) {
			return false
		}
		return true
	}

	visited := map[uuid.UUID]*graphNode{focus: {row: rows[0], hop: 0}}
	frontier := []store.GraphRow{rows[0]}
	for hop := 1; hop <= in.Depth && len(frontier) > 0 && len(visited) < maxGraphCandidates; hop++ {
		ids := make([]uuid.UUID, len(frontier))
		for i, r := range frontier {
			ids[i] = r.ID
		}
		var cand []uuid.UUID
		if walkStored {
			edges, err := s.st.EdgesTouching(ctx, ids, edgeTypes)
			if err != nil {
				return UIGraph{}, err
			}
			inFrontier := make(map[uuid.UUID]bool, len(ids))
			for _, id := range ids {
				inFrontier[id] = true
			}
			for _, e := range edges {
				for _, end := range []uuid.UUID{e.FromID, e.ToID} {
					if !inFrontier[end] && visited[end] == nil {
						cand = append(cand, end)
					}
				}
			}
		}
		var found []store.GraphRow
		if withBelongs {
			for _, r := range frontier {
				if p := parentOf(r); p != nil && visited[*p] == nil {
					cand = append(cand, *p)
				}
			}
			children, err := s.st.ChildRows(ctx, ids, kinds, statuses, maxGraphCandidates)
			if err != nil {
				return UIGraph{}, err
			}
			found = append(found, children...)
		}
		if len(cand) > 0 {
			slices.SortFunc(cand, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
			more, err := s.st.GraphRows(ctx, slices.Compact(cand))
			if err != nil {
				return UIGraph{}, err
			}
			found = append(found, more...)
		}
		frontier = frontier[:0:0]
		for _, r := range found {
			if visited[r.ID] != nil || !keep(r) {
				continue
			}
			visited[r.ID] = &graphNode{row: r, hop: hop}
			frontier = append(frontier, r)
		}
	}

	nodes := make([]*graphNode, 0, len(visited))
	for _, n := range visited {
		nodes = append(nodes, n)
	}
	slices.SortFunc(nodes, func(a, b *graphNode) int {
		return cmp.Or(
			cmp.Compare(a.hop, b.hop),
			cmp.Compare(slices.Index(kindPriority, domain.Kind(a.row.Kind)), slices.Index(kindPriority, domain.Kind(b.row.Kind))),
			b.row.UpdatedAt.Compare(a.row.UpdatedAt),
			strings.Compare(a.row.ID.String(), b.row.ID.String()),
		)
	})
	out := UIGraph{Focus: focus, Depth: in.Depth, Nodes: []UIGraphNode{}, Edges: []domain.Edge{}}
	if len(nodes) > in.Limit {
		nodes, out.Truncated = nodes[:in.Limit], true
	}
	kept := make(map[uuid.UUID]bool, len(nodes))
	ids := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		kept[n.row.ID], ids[i] = true, n.row.ID
	}

	present := map[uuid.UUID]int{}
	addEdge := func(e domain.Edge) {
		out.Edges = append(out.Edges, e)
		present[e.FromID]++
		present[e.ToID]++
	}
	if withBelongs {
		for _, n := range nodes {
			if p := parentOf(n.row); p != nil && kept[*p] {
				addEdge(domain.Edge{Type: domain.EdgeBelongsTo, FromID: n.row.ID, ToID: *p, CreatedAt: n.row.CreatedAt})
			}
		}
	}
	if walkStored {
		edges, err := s.st.EdgesTouching(ctx, ids, edgeTypes)
		if err != nil {
			return UIGraph{}, err
		}
		for _, e := range edges {
			if kept[e.FromID] && kept[e.ToID] {
				addEdge(e)
			}
		}
	}
	degrees, err := s.st.Degrees(ctx, ids)
	if err != nil {
		return UIGraph{}, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return UIGraph{}, err
	}
	for _, n := range nodes {
		r := n.row
		project := cat.slugOf(r.ProjectID)
		if domain.Kind(r.Kind) == domain.KindProject {
			project = cat.slugOf(&r.ID)
		}
		out.Nodes = append(out.Nodes, UIGraphNode{
			ID: r.ID, Kind: domain.Kind(r.Kind), Title: r.Title, Status: domain.Status(r.Status),
			ProjectID: r.ProjectID, ComponentID: r.ComponentID, Project: project, Hop: n.hop,
			Degree: degrees[r.ID], HiddenNeighbors: max(degrees[r.ID]-present[r.ID], 0),
		})
	}
	return out, nil
}

func (s *Service) graphFocus(ctx context.Context, in GraphInput) (uuid.UUID, error) {
	if in.Focus != "" {
		id, err := uuid.Parse(in.Focus)
		if err != nil {
			return uuid.Nil, tagField(invalid("focus %q is not a UUID", in.Focus), "focus")
		}
		return id, nil
	}
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return uuid.Nil, err
	}
	switch {
	case sc.Component != nil:
		return sc.Component.ID, nil
	case sc.Project != nil:
		return sc.Project.ID, nil
	}
	return uuid.Nil, tagField(invalid("path %q is not inside any registered project", in.Project), "project")
}

// parentOf is the target of a node's virtual belongs_to edge.
func parentOf(r store.GraphRow) *uuid.UUID {
	if r.ComponentID != nil {
		return r.ComponentID
	}
	return r.ProjectID
}
