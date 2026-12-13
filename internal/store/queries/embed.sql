-- Embeddings (phase P3). Vectors travel as pgvector text literals
-- ('[0.1,0.2,...]') so the pool needs no custom type registration.
-- Rationale: docs/adr/0002-embeddings.md.

-- name: PendingEmbeddings :many
SELECT id, version, kind, title, body, attrs
FROM nodes
WHERE embedding_status = 'pending'
ORDER BY (status = 'active') DESC, created_at, id
LIMIT @lim;

-- name: SetEmbedding :execrows
-- Guarded by version: if the node changed after it was read, the write is
-- skipped and the node stays pending for the next pass.
UPDATE nodes SET embedding = (@embedding::text)::vector, embedding_status = 'done'
WHERE id = @id AND version = @version AND embedding_status = 'pending';

-- name: MarkEmbeddingFailed :execrows
UPDATE nodes SET embedding_status = 'failed'
WHERE id = @id AND version = @version AND embedding_status = 'pending';

-- name: ResetEmbeddings :execrows
UPDATE nodes SET embedding = NULL, embedding_status = 'pending'
WHERE embedding_status = ANY(@statuses::text[]);

-- name: CountEmbeddingStatus :many
SELECT embedding_status, count(*)::int AS n FROM nodes GROUP BY embedding_status ORDER BY embedding_status;

-- name: SearchVector :many
-- Nearest neighbours by cosine distance (HNSW). Filters match SearchFTS.
SELECT n.id, n.kind, n.title, n.body, n.summary, n.status, n.project_id, n.updated_at,
       coalesce(p.attrs ->> 'slug', '')::text AS project_slug,
       (1 - (nd.embedding <=> (@embedding::text)::vector))::real AS similarity
FROM nodes nd
JOIN node_rows n ON n.id = nd.id
LEFT JOIN nodes p ON p.id = n.project_id
WHERE nd.embedding IS NOT NULL
  AND nd.status = ANY(@statuses::text[])
  AND (cardinality(@kinds::text[]) = 0 OR nd.kind = ANY(@kinds::text[]))
  AND nd.updated_at >= @since::timestamptz
ORDER BY nd.embedding <=> (@embedding::text)::vector
LIMIT @lim;

-- name: SimilarByEmbedding :many
-- Write-time duplicate check: active nodes of the same kind and project
-- whose cosine similarity to the new text is at least @min_similarity.
SELECT nd.id, (1 - (nd.embedding <=> (@embedding::text)::vector))::real AS similarity
FROM nodes nd
WHERE nd.kind = @kind AND nd.status = 'active'
  AND nd.project_id IS NOT DISTINCT FROM sqlc.narg(project_id)::uuid
  AND nd.embedding IS NOT NULL
  AND 1 - (nd.embedding <=> (@embedding::text)::vector) >= @min_similarity::real
ORDER BY nd.embedding <=> (@embedding::text)::vector
LIMIT @lim;
