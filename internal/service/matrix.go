package service

import (
	"cmp"
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// MatrixInput is GET /api/v1/conventions/matrix (docs/api.md).
type MatrixInput struct {
	Projects    []string
	Categories  []string
	Enforcement string
}

// Matrix item states.
const (
	StateInherited   = "inherited"
	StateOwn         = "own"
	StateOverrides   = "overrides"
	StateOverridden  = "overridden"
	StateComponent   = "component"
	StateConditional = "conditional"
)

// MatrixItem is one convention in a matrix cell.
type MatrixItem struct {
	ID             uuid.UUID    `json:"id"`
	Title          string       `json:"title"`
	Rule           string       `json:"rule"`
	Enforcement    string       `json:"enforcement"`
	Key            string       `json:"key,omitempty"`
	Level          domain.Level `json:"level"`
	State          string       `json:"state"`
	Overrides      []uuid.UUID  `json:"overrides,omitempty"`
	OverriddenBy   *uuid.UUID   `json:"overridden_by,omitempty"`
	AppliesToPaths []string     `json:"applies_to_paths,omitempty"`
	Component      string       `json:"component,omitempty"`
}

// MatrixCell is one (project, category) cell.
type MatrixCell struct {
	Inherited  bool              `json:"inherited"`
	Overridden bool              `json:"overridden"`
	Conflict   bool              `json:"conflict"`
	Items      []MatrixItem      `json:"items"`
	Conflicts  []domain.Conflict `json:"conflicts"`
}

// MatrixRow is the global row (project nil) or a project row.
type MatrixRow struct {
	Project   *string                         `json:"project"`
	ProjectID *uuid.UUID                      `json:"project_id"`
	Cells     map[domain.Category]*MatrixCell `json:"cells"`
}

// Matrix is the conventions matrix response.
type Matrix struct {
	Categories    []domain.Category `json:"categories"`
	Rows          []MatrixRow       `json:"rows"`
	ConflictCount int               `json:"conflict_count"`
}

var levelRank = map[domain.Level]int{domain.LevelGlobal: 0, domain.LevelProject: 1, domain.LevelComponent: 2, domain.LevelPath: 3}

// ConventionMatrix resolves conventions at the root of every project with
// domain.ResolveConventions (as lore_conventions does) and annotates what
// is inherited, overridden, component-scoped or conditional.
func (s *Service) ConventionMatrix(ctx context.Context, in MatrixInput) (Matrix, error) {
	cats := domain.Categories
	if len(in.Categories) > 0 {
		cats = nil
		for _, c := range in.Categories {
			if !isCategory(c) {
				return Matrix{}, tagField(invalid("category %q is invalid; one of: %s", c, categoryList()), "categories")
			}
			cats = append(cats, domain.Category(c))
		}
	}
	if in.Enforcement != "" && in.Enforcement != domain.EnforcementMust && in.Enforcement != domain.EnforcementShould {
		return Matrix{}, tagField(invalid("enforcement %q is invalid; one of: must, should", in.Enforcement), "enforcement")
	}
	cat, err := s.loadCatalog(ctx)
	if err != nil {
		return Matrix{}, err
	}
	projects := cat.projects
	if len(in.Projects) > 0 {
		projects = nil
		for _, slug := range in.Projects {
			id, ok := cat.bySlug[slug]
			if !ok {
				return Matrix{}, tagField(s.unknownSlug(ctx, slug), "projects")
			}
			for _, p := range cat.projects {
				if p.ID == id {
					projects = append(projects, p)
				}
			}
		}
	}
	convs, err := s.st.AllActiveConventions(ctx)
	if err != nil {
		return Matrix{}, err
	}
	var global []domain.Convention
	byProject := map[uuid.UUID][]domain.Convention{}
	for _, c := range convs {
		if c.Node.ProjectID == nil {
			global = append(global, c)
		} else {
			byProject[*c.Node.ProjectID] = append(byProject[*c.Node.ProjectID], c)
		}
	}
	out := Matrix{Categories: cats, Rows: []MatrixRow{}}
	keepItem := func(it MatrixItem, c domain.Category) bool {
		return slices.Contains(cats, c) && (in.Enforcement == "" || it.Enforcement == in.Enforcement)
	}

	// Global row: every global convention as is.
	row := MatrixRow{Cells: map[domain.Category]*MatrixCell{}}
	res := domain.ResolveConventions(global, domain.Scope{})
	for _, rc := range res.Conventions {
		it := matrixItem(rc.Convention, rc.Level, StateOwn)
		if keepItem(it, rc.Attrs.Category) {
			cell(row, rc.Attrs.Category).Items = append(cell(row, rc.Attrs.Category).Items, it)
		}
	}
	addConflicts(row, res.Conflicts, cats)
	out.Rows = append(out.Rows, row)

	for _, p := range projects {
		pid := p.ID
		row := MatrixRow{Project: cat.slugOf(&pid), ProjectID: &pid, Cells: map[domain.Category]*MatrixCell{}}
		var own, comps []domain.Convention
		for _, c := range byProject[pid] {
			if c.Node.ComponentID != nil {
				comps = append(comps, c)
			} else {
				own = append(own, c)
			}
		}
		res := domain.ResolveConventions(append(slices.Clone(global), own...), domain.Scope{ProjectID: &pid})
		winners := map[uuid.UUID]uuid.UUID{} // overridden id → overriding id
		kept := map[uuid.UUID]bool{}
		for _, rc := range res.Conventions {
			kept[rc.Node.ID] = true
			for _, o := range rc.Overrides {
				if _, ok := winners[o]; !ok {
					winners[o] = rc.Node.ID
				}
			}
			state := StateOwn
			switch {
			case rc.Node.ProjectID == nil:
				state = StateInherited
			case rc.Conditional:
				state = StateConditional
			case len(rc.Overrides) > 0:
				state = StateOverrides
			}
			it := matrixItem(rc.Convention, rc.Level, state)
			it.Overrides = rc.Overrides
			if keepItem(it, rc.Attrs.Category) {
				cell(row, rc.Attrs.Category).Items = append(cell(row, rc.Attrs.Category).Items, it)
			}
		}
		for _, g := range global {
			if kept[g.Node.ID] {
				continue
			}
			level := domain.LevelGlobal
			if len(g.Attrs.AppliesToPaths) > 0 {
				level = domain.LevelPath
			}
			it := matrixItem(g, level, StateOverridden)
			if w, ok := winners[g.Node.ID]; ok {
				it.OverriddenBy = &w
			}
			if keepItem(it, g.Attrs.Category) {
				cell(row, g.Attrs.Category).Items = append(cell(row, g.Attrs.Category).Items, it)
			}
		}
		for _, c := range comps {
			level := domain.LevelComponent
			if len(c.Attrs.AppliesToPaths) > 0 {
				level = domain.LevelPath
			}
			it := matrixItem(c, level, StateComponent)
			it.Component = cat.compPath[*c.Node.ComponentID]
			if keepItem(it, c.Attrs.Category) {
				cell(row, c.Attrs.Category).Items = append(cell(row, c.Attrs.Category).Items, it)
			}
		}
		// Global-level clashes are reported once, in the global row.
		var conflicts []domain.Conflict
		for _, cf := range res.Conflicts {
			if cf.Level != domain.LevelGlobal {
				conflicts = append(conflicts, cf)
			}
		}
		conflicts = append(conflicts, domain.FindConflicts(comps)...)
		addConflicts(row, conflicts, cats)
		out.Rows = append(out.Rows, row)
	}
	for _, r := range out.Rows {
		for _, c := range r.Cells {
			sortCell(c)
			out.ConflictCount += len(c.Conflicts)
		}
	}
	return out, nil
}

func matrixItem(c domain.Convention, level domain.Level, state string) MatrixItem {
	return MatrixItem{
		ID: c.Node.ID, Title: c.Node.Title, Rule: c.Attrs.Rule, Enforcement: c.Attrs.Enforcement, Key: c.Attrs.Key,
		Level: level, State: state, AppliesToPaths: c.Attrs.AppliesToPaths,
	}
}

func cell(r MatrixRow, c domain.Category) *MatrixCell {
	if r.Cells[c] == nil {
		r.Cells[c] = &MatrixCell{Items: []MatrixItem{}, Conflicts: []domain.Conflict{}}
	}
	return r.Cells[c]
}

func addConflicts(r MatrixRow, conflicts []domain.Conflict, cats []domain.Category) {
	for _, cf := range conflicts {
		if slices.Contains(cats, cf.Category) {
			c := cell(r, cf.Category)
			c.Conflicts = append(c.Conflicts, cf)
		}
	}
}

// sortCell orders items (must before should, then by level, overridden
// last) and sets the cell flags.
func sortCell(c *MatrixCell) {
	slices.SortFunc(c.Items, func(a, b MatrixItem) int {
		return cmp.Or(
			boolCmp(a.State == StateOverridden, b.State == StateOverridden),
			cmp.Compare(enforcementOrder(a.Enforcement), enforcementOrder(b.Enforcement)),
			cmp.Compare(levelRank[a.Level], levelRank[b.Level]),
			cmp.Compare(a.Title, b.Title),
		)
	})
	for _, it := range c.Items {
		c.Inherited = c.Inherited || it.State == StateInherited
		c.Overridden = c.Overridden || it.State == StateOverrides || it.State == StateOverridden
	}
	c.Conflict = len(c.Conflicts) > 0
}

func enforcementOrder(e string) int {
	if e == domain.EnforcementMust {
		return 0
	}
	return 1
}
