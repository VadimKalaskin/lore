// Package embed turns node text into vectors: an Ollama client (bge-m3,
// 1024 dimensions) and the background worker that fills nodes.embedding.
// Ollama is optional at runtime (A6): every caller treats errors from
// this package as "vectors unavailable", never as a reason to fail a write.
package embed

import (
	"context"
	"errors"
)

// Dim is the embedding dimension of the schema (vector(1024), bge-m3).
const Dim = 1024

// Errors returned by embedders. ErrUnavailable means "try again later"
// (connection refused, timeout, 5xx, model not pulled); ErrRejected means
// this particular input will not embed (4xx) and retrying is pointless.
var (
	ErrUnavailable = errors.New("embedder unavailable")
	ErrRejected    = errors.New("embedder rejected input")
)

// Embedder computes embeddings, one vector of Dim floats per text.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// One embeds a single text.
func One(ctx context.Context, e Embedder, text string) ([]float32, error) {
	vs, err := e.Embed(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vs[0], nil
}
