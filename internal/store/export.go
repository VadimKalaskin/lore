package store

import (
	"context"

	"github.com/VadimKalaskin/lore/internal/domain"
)

// ActiveNodes returns every active node except the given kinds, ordered by id.
func (s *Store) ActiveNodes(ctx context.Context, exclude []domain.Kind) ([]domain.Node, error) {
	ks := make([]string, len(exclude))
	for i, k := range exclude {
		ks[i] = string(k)
	}
	rows, err := s.q.ListActiveForExport(ctx, ks)
	if err != nil {
		return nil, mapErr("list active nodes", err)
	}
	return toNodes(rows), nil
}

// ActiveEdges returns the stored edges whose ends are both active, ordered by id.
func (s *Store) ActiveEdges(ctx context.Context) ([]domain.Edge, error) {
	rows, err := s.q.ListEdgesBetweenActive(ctx)
	if err != nil {
		return nil, mapErr("list active edges", err)
	}
	out := make([]domain.Edge, len(rows))
	for i, e := range rows {
		out[i] = toEdge(e)
	}
	return out, nil
}
