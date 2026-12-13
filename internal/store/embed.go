package store

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// EmbedItem is a node waiting for its embedding.
type EmbedItem struct {
	ID      uuid.UUID
	Version int
	Kind    domain.Kind
	Title   string
	Body    string
	Attrs   json.RawMessage
}

// FormatVector renders a vector as a pgvector text literal.
func FormatVector(v []float32) string {
	var b strings.Builder
	b.Grow(len(v) * 12)
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// PendingEmbeddings returns up to limit nodes with embedding_status=pending,
// active nodes first and oldest first within each group.
func (s *Store) PendingEmbeddings(ctx context.Context, limit int) ([]EmbedItem, error) {
	rows, err := s.q.PendingEmbeddings(ctx, int32(limit))
	if err != nil {
		return nil, mapErr("pending embeddings", err)
	}
	out := make([]EmbedItem, len(rows))
	for i, r := range rows {
		out[i] = EmbedItem{ID: r.ID, Version: int(r.Version), Kind: domain.Kind(r.Kind), Title: r.Title, Body: r.Body, Attrs: r.Attrs}
	}
	return out, nil
}

// SetEmbedding stores the embedding of node version and marks it done. It
// reports false when the node changed since it was read (it stays pending).
// Embeddings are derived data: no new version, updated_at is untouched.
func (s *Store) SetEmbedding(ctx context.Context, id uuid.UUID, version int, vec []float32) (bool, error) {
	n, err := s.q.SetEmbedding(ctx, dbq.SetEmbeddingParams{ID: id, Version: int32(version), Embedding: FormatVector(vec)})
	if err != nil {
		return false, mapErr("set embedding", err)
	}
	return n == 1, nil
}

// MarkEmbeddingFailed parks a node whose text the embedder rejects.
func (s *Store) MarkEmbeddingFailed(ctx context.Context, id uuid.UUID, version int) error {
	_, err := s.q.MarkEmbeddingFailed(ctx, dbq.MarkEmbeddingFailedParams{ID: id, Version: int32(version)})
	return mapErr("mark embedding failed", err)
}

// ResetEmbeddings drops embeddings in the given statuses and queues the nodes
// again (model change, retry of failed ones).
func (s *Store) ResetEmbeddings(ctx context.Context, statuses []string) (int64, error) {
	n, err := s.q.ResetEmbeddings(ctx, statuses)
	return n, mapErr("reset embeddings", err)
}

// EmbeddingCounts returns the number of nodes per embedding_status.
func (s *Store) EmbeddingCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.q.CountEmbeddingStatus(ctx)
	if err != nil {
		return nil, mapErr("count embeddings", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.EmbeddingStatus] = int(r.N)
	}
	return out, nil
}

// Similar is a node with its cosine similarity to a query vector.
type Similar struct {
	Node       domain.Node
	Similarity float32
}

// SimilarByEmbedding returns active nodes of the same kind and project with
// cosine similarity ≥ minSim to vec, most similar first.
func (s *Store) SimilarByEmbedding(ctx context.Context, kind domain.Kind, projectID *uuid.UUID, vec []float32, minSim float32, limit int) ([]Similar, error) {
	rows, err := s.q.SimilarByEmbedding(ctx, dbq.SimilarByEmbeddingParams{
		Embedding: FormatVector(vec), Kind: string(kind), ProjectID: projectID, MinSimilarity: minSim, Lim: int32(limit),
	})
	if err != nil {
		return nil, mapErr("similar by embedding", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(rows))
	sim := make(map[uuid.UUID]float32, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		sim[r.ID] = r.Similarity
	}
	nodes, err := s.GetNodes(ctx, ids)
	if err != nil {
		return nil, err
	}
	order := make(map[uuid.UUID]int, len(ids))
	for i, id := range ids {
		order[id] = i
	}
	sortByOrder(nodes, order)
	out := make([]Similar, len(nodes))
	for i, n := range nodes {
		out[i] = Similar{Node: n, Similarity: sim[n.ID]}
	}
	return out, nil
}
