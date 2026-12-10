# ADR-0002: Embeddings storage access and hybrid search

- Status: accepted
- Date: 2026-10-19
- Phase: P3

## Context

ADR-0001 already created `nodes.embedding vector(1024)`, `embedding_status`, the HNSW index and a partial
index on pending embeddings, so P3 needs no new tables. It does need SQL to fill and query embeddings
(`internal/store` is the only SQL owner) and two small changes to shared store behaviour. asks for
hybrid FTS + vector search with RRF, a `degraded` flag and cosine dedup at write; A6 requires writes to
keep working while Ollama is down.

## Decision

1. **Queue = `embedding_status`, not `ingest_jobs`.** The embed worker (`internal/embed`, inside
   `lore serve`) polls `embedding_status = 'pending'` through the existing partial index. Every write that
   changes the embedded text already resets the status (ADR-0001), so there is nothing to enqueue,
   nothing to lose when Ollama is down, and backfill of existing nodes is the same loop. `ingest_jobs`
   stays for P4 jobs (extraction, imports).
2. **Version-guarded writes.** `SetEmbedding` updates only if `version` still matches what the worker read
   and the node is still pending; a node edited meanwhile stays pending and is picked up again. Embedding is
   derived data: it creates no `node_versions` row and does not touch `updated_at` (freshness boosts).
3. **Failures.** Transport errors (Ollama down, timeout, 5xx) leave nodes pending and the worker backs off.
   A node whose text Ollama rejects (4xx) becomes `failed`; `lore embed --retry-failed` re-queues them.
4. **Re-embed on attrs change.** The embedded text includes key attrs (`rule`, `rationale`, `decision`,
   `context`, `goal`, …), so `UpdateNode` now resets the embedding when attrs change, not only title/body.
5. **Vectors as text literals.** Queries take the vector as `text` and cast with `::vector`; the pool needs
   no pgvector type registration (which would fail before the extension exists, e.g. on first migrate).
6. **Filtered HNSW.** The pool sets `hnsw.iterative_scan = relaxed_order` (pgvector ≥ 0.8) so filters on
   status/kind (commits will dominate the table after P4) do not truncate vector results. Results are
   re-sorted in Go anyway.
7. **Search** (`internal/search`): FTS top-N and vector top-N (N = max(5·limit, 50)) are fused with
   Reciprocal Rank Fusion, `score = Σ 1/(60 + rank)`, then multiplied by the boosts (project ×1.3,
   change/plan freshness half-life 30 days, `source` ×0.5). The same fusion runs with
   one list when vectors are unavailable, so scores stay comparable; `degraded: true` is set only when the
   vector side could not run (no embedder, Ollama down or slow, query embedding failed). Nodes that are
   still pending are found by FTS and do not make a response degraded.
8. **Dedup** (`lore_remember`, `lore_propose`): the new node's text is embedded synchronously (short
   timeout) and compared with active nodes of the same kind and project; cosine ≥ 0.92 →
   `duplicate_candidates`. The trigram title check (≥ 0.9) stays as a fallback for Ollama-down and for
   neighbours whose embedding is still pending; candidates are the union, vector matches first. The vector
   computed for dedup is stored right away, so the worker has nothing left to do for that node.
9. **FTS query routing by script** (`SearchFTS` now takes `ru_text` and `en_text`): Cyrillic query words go
   through `websearch_to_tsquery('russian')`, the rest through `'english'`. Parsing every word with both
   configs let Russian stopwords (“в”, “и”, “у”) survive the english parser and match any Russian
   document. The `tsv` column is unchanged. On the golden set this alone lifted MRR@10 from 0.753 to 0.808.

## Alternatives

- **`ingest_jobs` rows per node** — duplicates state that `embedding_status` already holds, needs
  enqueueing in every write path (including P4 ingesters) and can drift; rejected.
- **`pgvector-go` types + `AfterConnect` registration** — typed, but breaks connections to a database
  where the extension is not created yet; text literals cost ~10 KB per query and nothing else.
- **Weighted score sum instead of RRF** — needs score normalisation across FTS and cosine; fixes RRF.
- **Vector-only dedup** — misses duplicates whenever Ollama is down or the neighbour is still pending.

## Consequences

- `internal/store` gains `queries/embed.sql` and `embed.go`; `SearchFTS` changes its parameters; no migration.
- Search scores are now RRF-based (≈ 0.01–0.04) instead of `ts_rank_cd`; MCP goldens change accordingly.
- Changing the embedding model means `lore embed --all` (re-queues every node).
