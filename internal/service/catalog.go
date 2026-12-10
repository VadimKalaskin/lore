package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// catalog is a per-request snapshot of projects and components, used by the
// UI read models to turn ids into slugs and component paths.
type catalog struct {
	projects    []domain.Node
	attrs       map[uuid.UUID]domain.ProjectAttrs
	slug        map[uuid.UUID]string
	bySlug      map[string]uuid.UUID
	compPath    map[uuid.UUID]string
	compProject map[uuid.UUID]uuid.UUID
	compStack   map[uuid.UUID][]string
	components  map[uuid.UUID][]domain.Node // by project id
}

func (s *Service) loadCatalog(ctx context.Context) (*catalog, error) {
	projects, err := s.st.Projects(ctx)
	if err != nil {
		return nil, err
	}
	comps, err := s.st.Components(ctx)
	if err != nil {
		return nil, err
	}
	c := &catalog{
		projects: projects, attrs: map[uuid.UUID]domain.ProjectAttrs{},
		slug: map[uuid.UUID]string{}, bySlug: map[string]uuid.UUID{},
		compPath: map[uuid.UUID]string{}, compProject: map[uuid.UUID]uuid.UUID{},
		compStack: map[uuid.UUID][]string{}, components: map[uuid.UUID][]domain.Node{},
	}
	for _, p := range projects {
		var a domain.ProjectAttrs
		_ = json.Unmarshal(p.Attrs, &a)
		c.attrs[p.ID], c.slug[p.ID], c.bySlug[a.Slug] = a, a.Slug, p.ID
	}
	for _, cm := range comps {
		var a domain.ComponentAttrs
		_ = json.Unmarshal(cm.Attrs, &a)
		c.compPath[cm.ID], c.compStack[cm.ID] = a.Path, a.Stack
		if cm.ProjectID != nil {
			c.compProject[cm.ID] = *cm.ProjectID
			c.components[*cm.ProjectID] = append(c.components[*cm.ProjectID], cm)
		}
	}
	return c, nil
}

// slugOf returns the slug of a project id, or nil for global.
func (c *catalog) slugOf(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	if s, ok := c.slug[*id]; ok {
		return &s
	}
	return nil
}

// pathOf returns the path of a component id, or nil.
func (c *catalog) pathOf(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	if p, ok := c.compPath[*id]; ok {
		return &p
	}
	return nil
}

// Page is a cursor-paginated list (docs/api.md).
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
	Total      int     `json:"total"`
}

// Pagination limits shared by list endpoints.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

func pageSize(limit int) int {
	switch {
	case limit <= 0:
		return DefaultPageSize
	case limit > MaxPageSize:
		return MaxPageSize
	}
	return limit
}

// encodeCursor makes an opaque cursor out of any JSON value.
func encodeCursor(v any) *string {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	s := base64.RawURLEncoding.EncodeToString(raw)
	return &s
}

func decodeCursor(cursor string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return invalid("cursor %q is malformed; pass next_cursor from the previous response unchanged", cursor)
	}
	return nil
}

func parseKinds(names []string) ([]domain.Kind, error) {
	out := make([]domain.Kind, 0, len(names))
	for _, n := range names {
		k, err := domain.ParseKind(n)
		if err != nil {
			return nil, tagField(invalid("%v", err), "kinds")
		}
		out = append(out, k)
	}
	return out, nil
}

func parseStatuses(names []string, allowed ...domain.Status) ([]domain.Status, error) {
	out := make([]domain.Status, 0, len(names))
	for _, n := range names {
		st := domain.Status(n)
		ok := false
		for _, a := range allowed {
			ok = ok || a == st
		}
		if !ok {
			list := make([]string, len(allowed))
			for i, a := range allowed {
				list[i] = string(a)
			}
			return nil, tagField(invalid("status %q is invalid here; one of: %s", n, strings.Join(list, ", ")), "statuses")
		}
		out = append(out, st)
	}
	return out, nil
}

// defaultKinds is every kind except commits and sources, which would drown
// curated knowledge in lists and graphs.
func defaultKinds() []domain.Kind {
	out := make([]domain.Kind, 0, len(domain.Kinds))
	for _, k := range domain.Kinds {
		if k != domain.KindCommit && k != domain.KindSource {
			out = append(out, k)
		}
	}
	return out
}

var allStatuses = []domain.Status{
	domain.StatusDraft, domain.StatusActive, domain.StatusSuperseded, domain.StatusArchived, domain.StatusRejected,
}

// FieldError carries the JSON path of the offending input (REST `field`).
type FieldError interface{ Field() string }

type fieldError struct {
	error
	field string
}

func (e *fieldError) Field() string { return e.field }
func (e *fieldError) Unwrap() error { return e.error }

func tagField(err error, field string) error { return &fieldError{error: err, field: field} }

func itoa(n int) string { return strconv.Itoa(n) }
