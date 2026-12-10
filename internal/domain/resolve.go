package domain

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/google/uuid"
)

// Level is where a resolved convention comes from.
type Level string

// Levels from least to most specific.
const (
	LevelGlobal    Level = "global"
	LevelProject   Level = "project"
	LevelComponent Level = "component"
	LevelPath      Level = "path"
)

// Convention is an active convention node with its decoded attrs.
type Convention struct {
	Node  Node
	Attrs ConventionAttrs
}

// Scope is the point a resolution is made for. Path is relative to the
// project root with forward slashes; empty means "no specific path".
type Scope struct {
	ProjectID   *uuid.UUID
	ComponentID *uuid.UUID
	Path        string
}

// ResolvedConvention is a convention in effect for a scope.
type ResolvedConvention struct {
	Convention
	Level Level `json:"level"`
	// Conditional is set for path-scoped conventions when the scope has no
	// path: they are listed with their globs but override nothing.
	Conditional bool `json:"conditional,omitempty"`
	// Overrides lists less specific conventions with the same
	// (category, key) that this one replaced.
	Overrides []uuid.UUID `json:"overrides,omitempty"`
}

// Conflict is two or more active conventions with the same (category, key)
// on the same level of the same scope.
type Conflict struct {
	Category Category    `json:"category"`
	Key      string      `json:"key"`
	Level    Level       `json:"level"`
	IDs      []uuid.UUID `json:"ids"`
}

// Resolution is the outcome of ResolveConventions.
type Resolution struct {
	Conventions []ResolvedConvention `json:"conventions"`
	Conflicts   []Conflict           `json:"conflicts,omitempty"`
}

type candidate struct {
	conv        Convention
	level       Level
	rank        int
	conditional bool
}

// ResolveConventions picks the conventions in effect for scope from active
// conventions (callers pass only status=active). Levels: global → project →
// component → applies_to_paths; a more specific level overrides a less
// specific one with the same (category, attrs.key). Conventions without a
// key never override each other. must comes before should in the output.
func ResolveConventions(convs []Convention, scope Scope) Resolution {
	var cands []candidate
	for _, c := range convs {
		cand, ok := place(c, scope)
		if ok {
			cands = append(cands, cand)
		}
	}

	type groupKey struct {
		cat Category
		key string
	}
	groups := map[groupKey][]int{}
	for i, c := range cands {
		if c.conv.Attrs.Key == "" || c.conditional {
			continue
		}
		k := groupKey{c.conv.Attrs.Category, c.conv.Attrs.Key}
		groups[k] = append(groups[k], i)
	}

	dropped := make([]bool, len(cands))
	overrides := make([][]uuid.UUID, len(cands))
	var conflicts []Conflict
	for k, idx := range groups {
		top := -1
		for _, i := range idx {
			top = max(top, cands[i].rank)
		}
		var winners, losers []int
		for _, i := range idx {
			if cands[i].rank == top {
				winners = append(winners, i)
			} else {
				losers = append(losers, i)
			}
		}
		for _, l := range losers {
			dropped[l] = true
		}
		for _, w := range winners {
			for _, l := range losers {
				overrides[w] = append(overrides[w], cands[l].conv.Node.ID)
			}
			slices.SortFunc(overrides[w], compareUUID)
		}
		if len(winners) > 1 {
			ids := make([]uuid.UUID, len(winners))
			for i, w := range winners {
				ids[i] = cands[w].conv.Node.ID
			}
			slices.SortFunc(ids, compareUUID)
			conflicts = append(conflicts, Conflict{
				Category: k.cat, Key: k.key, Level: cands[winners[0]].level, IDs: ids,
			})
		}
	}

	res := Resolution{Conflicts: conflicts}
	for i, c := range cands {
		if dropped[i] {
			continue
		}
		res.Conventions = append(res.Conventions, ResolvedConvention{
			Convention: c.conv, Level: c.level, Conditional: c.conditional, Overrides: overrides[i],
		})
	}
	slices.SortFunc(res.Conventions, compareResolved)
	slices.SortFunc(res.Conflicts, func(a, b Conflict) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.Key, b.Key))
	})
	return res
}

// place decides whether c applies to scope and at which level.
func place(c Convention, scope Scope) (candidate, bool) {
	n := c.Node
	cand := candidate{conv: c}
	switch {
	case n.ProjectID == nil:
		cand.level, cand.rank = LevelGlobal, 0
	case n.ComponentID == nil:
		if scope.ProjectID == nil || *n.ProjectID != *scope.ProjectID {
			return cand, false
		}
		cand.level, cand.rank = LevelProject, 1
	default:
		if scope.ComponentID == nil || *n.ComponentID != *scope.ComponentID {
			return cand, false
		}
		cand.level, cand.rank = LevelComponent, 2
	}
	if len(c.Attrs.AppliesToPaths) == 0 {
		return cand, true
	}
	cand.level = LevelPath
	if scope.Path == "" {
		cand.conditional = true
		return cand, true
	}
	if !MatchAnyGlob(c.Attrs.AppliesToPaths, scope.Path) {
		return cand, false
	}
	// Path-scoped rules are more specific than any unscoped level, and keep
	// the order of their base level among themselves.
	cand.rank += 3
	return cand, true
}

// MatchAnyGlob reports whether rel (relative, slash-separated) matches any
// glob. A glob without "/" also matches the base name at any depth, like
// .gitignore ("*.php" matches "app/Models/User.php"). A glob that matches a
// directory prefix matches everything below it ("src/be" matches "src/be/x.go").
func MatchAnyGlob(globs []string, rel string) bool {
	rel = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
	for _, g := range globs {
		g = strings.TrimPrefix(strings.TrimSpace(g), "./")
		if g == "" {
			continue
		}
		if ok, _ := doublestar.Match(g, rel); ok {
			return true
		}
		if !strings.Contains(g, "/") {
			if ok, _ := doublestar.Match(g, path.Base(rel)); ok {
				return true
			}
			continue
		}
		if ok, _ := doublestar.Match(strings.TrimSuffix(g, "/")+"/**", rel); ok {
			return true
		}
	}
	return false
}

// FindConflicts reports conflicts across all scopes, for `lore doctor` and
// the UI: same (category, key) at the same level of the same owner, where
// path-scoped conventions only clash when their glob sets are identical.
func FindConflicts(convs []Convention) []Conflict {
	type k struct {
		owner string
		level Level
		globs string
		cat   Category
		key   string
	}
	groups := map[k][]uuid.UUID{}
	for _, c := range convs {
		if c.Attrs.Key == "" {
			continue
		}
		n := c.Node
		gk := k{cat: c.Attrs.Category, key: c.Attrs.Key}
		switch {
		case n.ProjectID == nil:
			gk.owner, gk.level = "global", LevelGlobal
		case n.ComponentID == nil:
			gk.owner, gk.level = n.ProjectID.String(), LevelProject
		default:
			gk.owner, gk.level = n.ComponentID.String(), LevelComponent
		}
		if len(c.Attrs.AppliesToPaths) > 0 {
			globs := slices.Clone(c.Attrs.AppliesToPaths)
			slices.Sort(globs)
			gk.level, gk.globs = LevelPath, strings.Join(globs, "\x00")
		}
		groups[gk] = append(groups[gk], n.ID)
	}
	var out []Conflict
	for gk, ids := range groups {
		if len(ids) < 2 {
			continue
		}
		slices.SortFunc(ids, compareUUID)
		out = append(out, Conflict{Category: gk.cat, Key: gk.key, Level: gk.level, IDs: ids})
	}
	slices.SortFunc(out, func(a, b Conflict) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.Key, b.Key), compareUUID(a.IDs[0], b.IDs[0]))
	})
	return out
}

func compareResolved(a, b ResolvedConvention) int {
	return cmp.Or(
		cmp.Compare(enforcementRank(a.Attrs.Enforcement), enforcementRank(b.Attrs.Enforcement)),
		boolRank(a.Conditional, b.Conditional),
		cmp.Compare(slices.Index(Categories, a.Attrs.Category), slices.Index(Categories, b.Attrs.Category)),
		cmp.Compare(a.Node.Title, b.Node.Title),
		compareUUID(a.Node.ID, b.Node.ID),
	)
}

func enforcementRank(e string) int {
	if e == EnforcementMust {
		return 0
	}
	return 1
}

// boolRank orders false before true.
func boolRank(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

func compareUUID(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) }
