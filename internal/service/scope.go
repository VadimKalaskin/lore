package service

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/gitpath"
)

// Scope is a resolved `project` argument: a slug or an absolute path.
type Scope struct {
	Project   *domain.Node
	Component *domain.Node
	// Root is the project path that matched (empty for slug lookups).
	Root string
	// RelPath is the matched path relative to Root ("" at the root).
	RelPath string
	// Unknown is set when a path did not match any registered project.
	Unknown bool
}

// Slug returns the project slug or "".
func (sc Scope) Slug() string {
	if sc.Project == nil {
		return ""
	}
	var a domain.ProjectAttrs
	_ = json.Unmarshal(sc.Project.Attrs, &a)
	return a.Slug
}

// ComponentPath returns the component path or "".
func (sc Scope) ComponentPath() string {
	if sc.Component == nil {
		return ""
	}
	var a domain.ComponentAttrs
	_ = json.Unmarshal(sc.Component.Attrs, &a)
	return a.Path
}

// ProjectID returns the project id or nil.
func (sc Scope) ProjectID() *uuid.UUID {
	if sc.Project == nil {
		return nil
	}
	id := sc.Project.ID
	return &id
}

// ComponentID returns the component id or nil.
func (sc Scope) ComponentID() *uuid.UUID {
	if sc.Component == nil {
		return nil
	}
	id := sc.Component.ID
	return &id
}

// IsPathRef reports whether a project argument is a path rather than a slug.
func IsPathRef(ref string) bool {
	return strings.HasPrefix(ref, "/") || ref == "~" || strings.HasPrefix(ref, "~/")
}

// ResolveScope resolves a slug or absolute path. An empty ref or a path
// outside every project gives an empty scope (global knowledge only); an
// unknown slug is an error so that the caller can correct a typo.
func (s *Service) ResolveScope(ctx context.Context, ref string) (Scope, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Scope{}, nil
	}
	if !IsPathRef(ref) {
		p, err := s.st.ProjectBySlug(ctx, ref)
		if err != nil {
			return Scope{}, s.unknownSlug(ctx, ref)
		}
		return Scope{Project: &p}, nil
	}
	path, err := normalizePath(ref)
	if err != nil {
		return Scope{}, invalid("project path %q: %v", ref, err)
	}
	projects, err := s.st.Projects(ctx)
	if err != nil {
		return Scope{}, err
	}
	best, bestRoot := matchProject(projects, path)
	// A linked worktree (a sibling checkout or .claude/worktrees/<name>)
	// belongs to its repository's project, at the same relative path.
	if best == nil || strings.HasPrefix(relPath(bestRoot, path), ".claude/worktrees/") {
		if main, ok := gitpath.MainCheckout(path); ok {
			main = resolveSymlinks(main)
			if p, root := matchProject(projects, main); p != nil {
				best, bestRoot, path = p, root, main
			}
		}
	}
	if best == nil {
		return Scope{Unknown: true}, nil
	}
	sc := Scope{Project: best, Root: bestRoot, RelPath: relPath(bestRoot, path)}
	comps, err := s.st.Components(ctx)
	if err != nil {
		return Scope{}, err
	}
	bestLen := -1
	for i := range comps {
		c := comps[i]
		if c.ProjectID == nil || *c.ProjectID != best.ID {
			continue
		}
		var a domain.ComponentAttrs
		if err := json.Unmarshal(c.Attrs, &a); err != nil {
			continue
		}
		cp := filepath.Clean(a.Path)
		if hasPathPrefix(sc.RelPath, cp) && len(cp) > bestLen {
			sc.Component, bestLen = &comps[i], len(cp)
		}
	}
	return sc, nil
}

// matchProject returns the project with the longest root containing path.
func matchProject(projects []domain.Node, path string) (*domain.Node, string) {
	var best *domain.Node
	bestRoot := ""
	for i := range projects {
		var a domain.ProjectAttrs
		if err := json.Unmarshal(projects[i].Attrs, &a); err != nil {
			continue
		}
		for _, root := range a.Paths {
			root, err := normalizePath(root)
			if err != nil {
				continue
			}
			if hasPathPrefix(path, root) && len(root) > len(bestRoot) {
				best, bestRoot = &projects[i], root
			}
		}
	}
	return best, bestRoot
}

// resolveWriteScope is ResolveScope for writes: a path outside every
// project is rejected instead of silently turning the node global.
func (s *Service) resolveWriteScope(ctx context.Context, ref string) (Scope, error) {
	sc, err := s.ResolveScope(ctx, ref)
	if err != nil {
		return sc, err
	}
	if sc.Unknown {
		return sc, invalid("path %q is not inside any registered project; pass a project slug, run `lore projects scan`, or omit project to store the node globally", ref)
	}
	return sc, nil
}

func (s *Service) unknownSlug(ctx context.Context, slug string) error {
	projects, err := s.st.Projects(ctx)
	if err != nil {
		return err
	}
	slugs := make([]string, 0, len(projects))
	for _, p := range projects {
		var a domain.ProjectAttrs
		_ = json.Unmarshal(p.Attrs, &a)
		slugs = append(slugs, a.Slug)
	}
	if len(slugs) > 30 {
		slugs = append(slugs[:30], "…")
	}
	return invalid("unknown project %q; pass the absolute cwd or one of: %s", slug, strings.Join(slugs, ", "))
}

// normalizePath expands ~, cleans the path and resolves symlinks when the
// path exists, so /tmp and /private/tmp style aliases compare equal.
func normalizePath(p string) (string, error) {
	p, err := config.ExpandHome(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("must be absolute")
	}
	return resolveSymlinks(filepath.Clean(p)), nil
}

// resolveSymlinks resolves symlinks in the longest existing prefix of p, so
// paths of files that do not exist (yet) still compare equal to their roots.
func resolveSymlinks(p string) string {
	rest := ""
	for cur := p; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func hasPathPrefix(path, prefix string) bool {
	if prefix == "." || prefix == "" {
		return true
	}
	return path == prefix || strings.HasPrefix(path, strings.TrimSuffix(prefix, string(filepath.Separator))+string(filepath.Separator))
}

func relPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// RelativeTo converts an explicit file path argument to a project-relative
// slash path. Absolute paths outside the project are rejected.
func (sc Scope) RelativeTo(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if !IsPathRef(p) {
		return filepath.ToSlash(filepath.Clean(p)), nil
	}
	abs, err := config.ExpandHome(p)
	if err != nil {
		return "", err
	}
	abs = resolveSymlinks(filepath.Clean(abs))
	roots := []string{sc.Root}
	if sc.Root == "" && sc.Project != nil {
		var a domain.ProjectAttrs
		_ = json.Unmarshal(sc.Project.Attrs, &a)
		roots = a.Paths
	}
	candidates := []string{abs}
	if main, ok := gitpath.MainCheckout(abs); ok {
		// A file of a linked worktree is the same file of the main checkout.
		candidates = []string{resolveSymlinks(main), abs}
	}
	for _, c := range candidates {
		for _, root := range roots {
			if root == "" {
				continue
			}
			if r, err := normalizePath(root); err == nil && hasPathPrefix(c, r) {
				return relPath(r, c), nil
			}
		}
	}
	return "", invalid("path %q is outside project %q", p, sc.Slug())
}
