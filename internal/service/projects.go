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
	"github.com/VadimKalaskin/lore/internal/store"
)

// ComponentItem is a component in the project list.
type ComponentItem struct {
	ID    uuid.UUID `json:"id"`
	Path  string    `json:"path"`
	Title string    `json:"title"`
	Stack []string  `json:"stack"`
}

// ProjectItem is one row of GET /api/v1/projects (docs/api.md).
type ProjectItem struct {
	ID            uuid.UUID       `json:"id"`
	Slug          string          `json:"slug"`
	Title         string          `json:"title"`
	Status        domain.Status   `json:"status"`
	Paths         []string        `json:"paths"`
	Stack         []string        `json:"stack"`
	DefaultBranch string          `json:"default_branch"`
	Components    []ComponentItem `json:"components"`
	Counts        map[string]int  `json:"counts"`
}

// ProjectList is the project list response.
type ProjectList struct {
	Items []ProjectItem `json:"items"`
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ProjectList returns every project with its components and node counts.
func (s *Service) ProjectList(ctx context.Context) (ProjectList, error) {
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return ProjectList{}, err
	}
	counts, err := s.st.CountByProject(ctx)
	if err != nil {
		return ProjectList{}, err
	}
	byProject := map[uuid.UUID]map[string]int{}
	for _, c := range counts {
		m := byProject[c.ProjectID]
		if m == nil {
			m = map[string]int{}
			byProject[c.ProjectID] = m
		}
		switch domain.Status(c.Status) {
		case domain.StatusActive:
			m[c.Kind] += int(c.N)
		case domain.StatusDraft:
			m["draft"] += int(c.N)
		}
	}
	out := ProjectList{Items: make([]ProjectItem, 0, len(cat.projects))}
	for _, p := range cat.projects {
		a := cat.attrs[p.ID]
		it := ProjectItem{
			ID: p.ID, Slug: a.Slug, Title: p.Title, Status: p.Status, Paths: orEmpty(a.Paths), Stack: orEmpty(a.Stack),
			DefaultBranch: a.DefaultBranch, Components: []ComponentItem{}, Counts: byProject[p.ID],
		}
		if it.Counts == nil {
			it.Counts = map[string]int{}
		}
		for _, c := range cat.components[p.ID] {
			it.Components = append(it.Components, ComponentItem{
				ID: c.ID, Path: cat.compPath[c.ID], Title: c.Title, Stack: orEmpty(cat.compStack[c.ID]),
			})
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// MapInput is GET /api/v1/projects/map (docs/api.md).
type MapInput struct {
	Level           string
	Since           *time.Time
	IncludeInactive bool
}

// MapCounts counts decisions and changes.
type MapCounts struct {
	Decision int `json:"decision"`
	Change   int `json:"change"`
}

func (c *MapCounts) add(kind string) {
	if domain.Kind(kind) == domain.KindDecision {
		c.Decision++
	} else {
		c.Change++
	}
}

// MapNode is a project (or component) on the map.
type MapNode struct {
	ID               uuid.UUID   `json:"id"`
	Kind             domain.Kind `json:"kind"`
	Slug             string      `json:"slug"`
	Title            string      `json:"title"`
	ProjectID        *uuid.UUID  `json:"project_id"`
	Stack            []string    `json:"stack"`
	Counts           MapCounts   `json:"counts"`
	AffectedByGlobal MapCounts   `json:"affected_by_global"`
}

// MapAffects aggregates the decisions and changes of A that affect B.
type MapAffects struct {
	Decisions       int         `json:"decisions"`
	Changes         int         `json:"changes"`
	BreakingChanges int         `json:"breaking_changes"`
	LastAt          time.Time   `json:"last_at"`
	NodeIDs         []uuid.UUID `json:"node_ids"`
}

// MapEdge is one ordered pair (A, B) on the map.
type MapEdge struct {
	FromID    uuid.UUID   `json:"from_id"`
	ToID      uuid.UUID   `json:"to_id"`
	DependsOn bool        `json:"depends_on"`
	Affects   *MapAffects `json:"affects"`
}

// ProjectMap is the Projects map response.
type ProjectMap struct {
	Level string    `json:"level"`
	Nodes []MapNode `json:"nodes"`
	Edges []MapEdge `json:"edges"`
}

const maxMapNodeIDs = 20

// ProjectsMap builds inter-project edges from depends_on edges and from
// decisions/changes of A that affect B.
func (s *Service) ProjectsMap(ctx context.Context, in MapInput) (ProjectMap, error) {
	level := in.Level
	if level == "" {
		level = "project"
	}
	if level != "project" && level != "component" {
		return ProjectMap{}, tagField(invalid("level %q is invalid; one of: project, component", in.Level), "level")
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return ProjectMap{}, err
	}
	out := ProjectMap{Level: level, Nodes: []MapNode{}, Edges: []MapEdge{}}
	nodes := map[uuid.UUID]*MapNode{}
	var order []uuid.UUID
	for _, p := range cat.projects {
		a := cat.attrs[p.ID]
		nodes[p.ID] = &MapNode{ID: p.ID, Kind: domain.KindProject, Slug: a.Slug, Title: p.Title, Stack: orEmpty(a.Stack)}
		order = append(order, p.ID)
		if level == "component" {
			for _, c := range cat.components[p.ID] {
				pid := p.ID
				nodes[c.ID] = &MapNode{
					ID: c.ID, Kind: domain.KindComponent, Slug: a.Slug + "/" + cat.compPath[c.ID], Title: c.Title,
					ProjectID: &pid, Stack: orEmpty(cat.compStack[c.ID]),
				}
				order = append(order, c.ID)
			}
		}
	}
	// mapID is the map node an owner (project_id, component_id) rolls up to.
	mapID := func(projectID, componentID *uuid.UUID) (uuid.UUID, bool) {
		if level == "component" && componentID != nil {
			if _, ok := nodes[*componentID]; ok {
				return *componentID, true
			}
		}
		if projectID != nil {
			if _, ok := nodes[*projectID]; ok {
				return *projectID, true
			}
		}
		return uuid.Nil, false
	}
	statuses := []domain.Status{domain.StatusActive}
	if in.IncludeInactive {
		statuses = append(statuses, domain.InactiveVisible...)
	}
	counted := func(status string, at time.Time) bool {
		return slices.Contains(statuses, domain.Status(status)) && (in.Since == nil || !at.Before(*in.Since))
	}
	items, err := s.st.ListNodes(ctx, store.NodeFilter{
		Kinds: []domain.Kind{domain.KindDecision, domain.KindChange}, Statuses: statuses, Limit: 100_000,
	})
	if err != nil {
		return ProjectMap{}, err
	}
	for _, it := range items {
		if !counted(it.Status, it.ValidFrom) {
			continue
		}
		if id, ok := mapID(it.ProjectID, it.ComponentID); ok {
			nodes[id].Counts.add(it.Kind)
		}
	}

	type pair struct{ from, to uuid.UUID }
	edges := map[pair]*MapEdge{}
	edgeOf := func(from, to uuid.UUID) *MapEdge {
		k := pair{from, to}
		if edges[k] == nil {
			edges[k] = &MapEdge{FromID: from, ToID: to}
		}
		return edges[k]
	}
	deps, err := s.st.EdgesOfType(ctx, domain.EdgeDependsOn)
	if err != nil {
		return ProjectMap{}, err
	}
	ownerOf := func(id uuid.UUID) (uuid.UUID, bool) {
		if _, ok := nodes[id]; ok {
			return id, true
		}
		if p, ok := cat.compProject[id]; ok {
			return mapID(&p, &id)
		}
		return uuid.Nil, false
	}
	for _, e := range deps {
		from, ok1 := ownerOf(e.FromID)
		to, ok2 := ownerOf(e.ToID)
		if ok1 && ok2 && from != to {
			edgeOf(from, to).DependsOn = true
		}
	}
	affects, err := s.st.AffectsEdges(ctx)
	if err != nil {
		return ProjectMap{}, err
	}
	for _, e := range affects {
		if !counted(e.Status, e.ValidFrom) {
			continue
		}
		var to uuid.UUID
		var ok bool
		if domain.Kind(e.ToKind) == domain.KindComponent {
			to, ok = mapID(e.ToProjectID, &e.ToID)
		} else {
			to, ok = mapID(&e.ToID, nil)
		}
		if !ok {
			continue
		}
		if e.FromProjectID == nil {
			nodes[to].AffectedByGlobal.add(e.Kind)
			continue
		}
		from, ok := mapID(e.FromProjectID, e.FromComponentID)
		if !ok || from == to {
			continue
		}
		me := edgeOf(from, to)
		if me.Affects == nil {
			me.Affects = &MapAffects{NodeIDs: []uuid.UUID{}}
		}
		a := me.Affects
		if domain.Kind(e.Kind) == domain.KindDecision {
			a.Decisions++
		} else {
			a.Changes++
			if e.Breaking {
				a.BreakingChanges++
			}
		}
		if e.ValidFrom.After(a.LastAt) {
			a.LastAt = e.ValidFrom.UTC()
		}
		// Rows come newest first.
		if len(a.NodeIDs) < maxMapNodeIDs && !slices.Contains(a.NodeIDs, e.FromID) {
			a.NodeIDs = append(a.NodeIDs, e.FromID)
		}
	}
	for _, id := range order {
		out.Nodes = append(out.Nodes, *nodes[id])
	}
	for _, e := range edges {
		out.Edges = append(out.Edges, *e)
	}
	slices.SortFunc(out.Edges, func(a, b MapEdge) int {
		return cmp.Or(strings.Compare(nodes[a.FromID].Slug, nodes[b.FromID].Slug), strings.Compare(nodes[a.ToID].Slug, nodes[b.ToID].Slug))
	})
	return out, nil
}

// PlansInput is GET /api/v1/plans (docs/api.md).
type PlansInput struct {
	Project         string
	ProjectOnly     bool
	IncludeInactive bool
}

// PlanCard is a plan on the kanban.
type PlanCard struct {
	ID         uuid.UUID         `json:"id"`
	Title      string            `json:"title"`
	Status     domain.Status     `json:"status"`
	Version    int               `json:"version"`
	Project    *string           `json:"project"`
	ProjectID  *uuid.UUID        `json:"project_id"`
	Component  *string           `json:"component"`
	Goal       string            `json:"goal"`
	Due        *string           `json:"due"`
	Steps      []domain.PlanStep `json:"steps"`
	StepsDone  int               `json:"steps_done"`
	StepsTotal int               `json:"steps_total"`
	Progress   float64           `json:"progress"`
	DependsOn  []Peer            `json:"depends_on"`
	Overdue    bool              `json:"overdue"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// PlanColumn is one kanban column.
type PlanColumn struct {
	PlanStatus string     `json:"plan_status"`
	Plans      []PlanCard `json:"plans"`
	Truncated  bool       `json:"truncated,omitempty"`
}

// PlanBoard is the kanban response.
type PlanBoard struct {
	Columns []PlanColumn `json:"columns"`
}

const maxPlansPerColumn = 200

// Plans returns plans grouped by plan_status, always five columns.
func (s *Service) Plans(ctx context.Context, in PlansInput) (PlanBoard, error) {
	f := store.NodeFilter{Kinds: []domain.Kind{domain.KindPlan}, Statuses: []domain.Status{domain.StatusActive}, Limit: 100_000}
	if in.IncludeInactive {
		f.Statuses = append(f.Statuses, domain.InactiveVisible...)
	}
	if in.Project != "" {
		sc, err := s.ResolveScope(ctx, in.Project)
		if err != nil {
			return PlanBoard{}, err
		}
		nobody := uuid.Nil
		f.ProjectID, f.WithGlobal = &nobody, true
		if sc.Project != nil {
			f.ProjectID, f.WithGlobal = sc.ProjectID(), !in.ProjectOnly
		}
	}
	rows, err := s.st.ListNodes(ctx, f)
	if err != nil {
		return PlanBoard{}, err
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return PlanBoard{}, err
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	deps := map[uuid.UUID][]Peer{}
	if len(ids) > 0 {
		edges, err := s.st.EdgesTouching(ctx, ids, []domain.EdgeType{domain.EdgeDependsOn})
		if err != nil {
			return PlanBoard{}, err
		}
		var targets []uuid.UUID
		for _, e := range edges {
			targets = append(targets, e.ToID)
		}
		peers, err := s.st.GraphRows(ctx, targets)
		if err != nil {
			return PlanBoard{}, err
		}
		byID := map[uuid.UUID]store.GraphRow{}
		for _, p := range peers {
			byID[p.ID] = p
		}
		for _, e := range edges {
			if p, ok := byID[e.ToID]; ok && domain.Kind(p.Kind) == domain.KindPlan && slices.Contains(ids, e.FromID) {
				deps[e.FromID] = append(deps[e.FromID], Peer{ID: p.ID, Kind: domain.Kind(p.Kind), Title: p.Title, Status: domain.Status(p.Status)})
			}
		}
	}
	today := s.now().Format(time.DateOnly)
	board := PlanBoard{}
	cols := map[string]*PlanColumn{}
	for _, st := range domain.PlanStatuses() {
		board.Columns = append(board.Columns, PlanColumn{PlanStatus: st, Plans: []PlanCard{}})
	}
	for i := range board.Columns {
		cols[board.Columns[i].PlanStatus] = &board.Columns[i]
	}
	for _, r := range rows {
		var a domain.PlanAttrs
		_ = json.Unmarshal(r.Attrs, &a)
		c := PlanCard{
			ID: r.ID, Title: r.Title, Status: domain.Status(r.Status), Version: int(r.Version),
			Project: cat.slugOf(r.ProjectID), ProjectID: r.ProjectID, Component: cat.pathOf(r.ComponentID),
			Goal: a.Goal, Steps: a.Steps, StepsTotal: len(a.Steps), DependsOn: deps[r.ID], UpdatedAt: r.UpdatedAt,
		}
		if c.Steps == nil {
			c.Steps = []domain.PlanStep{}
		}
		if c.DependsOn == nil {
			c.DependsOn = []Peer{}
		}
		for _, st := range a.Steps {
			if st.Done {
				c.StepsDone++
			}
		}
		if c.StepsTotal > 0 {
			c.Progress = float64(c.StepsDone) / float64(c.StepsTotal)
		}
		if a.Due != "" {
			due := a.Due
			c.Due = &due
			c.Overdue = due < today && a.PlanStatus != "done" && a.PlanStatus != "dropped"
		}
		col := cols[a.PlanStatus]
		if col == nil {
			col = cols["idea"]
		}
		col.Plans = append(col.Plans, c)
	}
	for i := range board.Columns {
		col := &board.Columns[i]
		slices.SortFunc(col.Plans, func(a, b PlanCard) int {
			switch {
			case a.Due == nil && b.Due != nil:
				return 1
			case a.Due != nil && b.Due == nil:
				return -1
			case a.Due != nil && *a.Due != *b.Due:
				return strings.Compare(*a.Due, *b.Due)
			}
			return b.UpdatedAt.Compare(a.UpdatedAt)
		})
		if len(col.Plans) > maxPlansPerColumn {
			col.Plans, col.Truncated = col.Plans[:maxPlansPerColumn], true
		}
	}
	return board, nil
}
