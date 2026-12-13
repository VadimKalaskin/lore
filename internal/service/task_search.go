package service

import (
	"context"
	"regexp"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/search"
)

var taskReference = regexp.MustCompile("^task:[1-9][0-9]*$")

// SearchForAgent recognizes exact task tags only for scoped searches.
func (s *Service) SearchForAgent(ctx context.Context, in SearchInput) (search.Result, error) {
	if in.Project != "" && taskReference.MatchString(in.Query) {
		return s.searchTask(ctx, in)
	}
	return s.Search(ctx, in)
}

// searchTask returns exact project-local matches followed by their direct
// neighbors. Both endpoints must belong to the requested project.
func (s *Service) searchTask(ctx context.Context, in SearchInput) (search.Result, error) {
	out := search.Result{Hits: []search.Hit{}}
	sc, err := s.ResolveScope(ctx, in.Project)
	if err != nil {
		return out, err
	}
	if sc.Project == nil || !taskReference.MatchString(in.Query) {
		return out, invalid("provide a registered project and task:<number>")
	}
	kinds := []string{}
	for _, v := range in.Kinds {
		k, err := domain.ParseKind(v)
		if err != nil {
			return out, invalid("%v", err)
		}
		kinds = append(kinds, string(k))
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.st.Pool().Query(ctx, `WITH matches AS (
 SELECT id FROM nodes WHERE project_id=$1 AND tags @> ARRAY[$2::text]
 AND (status='active' OR ($3 AND status IN ('superseded','archived')))
 ), related AS (
 SELECT to_id AS id FROM edges WHERE type='relates_to' AND from_id IN (SELECT id FROM matches)
 UNION SELECT from_id FROM edges WHERE type='relates_to' AND to_id IN (SELECT id FROM matches)
 )
 SELECT id,kind,title,summary,status,id IN (SELECT id FROM matches) AS direct
 FROM nodes WHERE project_id=$1 AND (id IN (SELECT id FROM matches) OR id IN (SELECT id FROM related))
 AND (status='active' OR ($3 AND status IN ('superseded','archived')))
 AND (cardinality($4::text[])=0 OR kind=ANY($4::text[]))
 ORDER BY direct DESC,updated_at DESC,id LIMIT $5`, sc.Project.ID, in.Query, in.IncludeInactive, kinds, min(limit, MaxSearchLimit))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	slug := sc.Slug()
	for rows.Next() {
		h := search.Hit{Project: &slug, Score: 0.5}
		var direct bool
		if err := rows.Scan(&h.ID, &h.Kind, &h.Title, &h.Snippet, &h.Status, &direct); err != nil {
			return out, err
		}
		if direct {
			h.Score = 1
		}
		out.Hits = append(out.Hits, h)
	}
	return out, rows.Err()
}
