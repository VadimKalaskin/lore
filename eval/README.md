# Search evaluation

`queries.yaml` is the golden set for success criteria S4 and S5: 37 RU/EN queries over the fictional
Acme demo dataset (`internal/demo`), each with the node titles (or ids) a good search must return.
Queries are phrased the way an agent asks and do not repeat titles verbatim; a few Russian queries
target English nodes on purpose, which only vector search can answer.

Run it against a dedicated database (never your real one: the demo refuses to seed a database that
already holds other nodes unless `--force`):

```bash
lore --config /path/to/demo-config.yaml migrate
lore --config /path/to/demo-config.yaml demo seed   # 45 nodes: 3 projects, conventions, decisions, changes, plans, ...
lore --config /path/to/demo-config.yaml eval                 # recall@5, MRR@10, hit@1; lists imperfect queries with their top 5; exit 1 if recall@5 < 0.8
lore --config /path/to/demo-config.yaml eval --fts-only      # the same without vectors (what agents get while Ollama is down)
lore --config /path/to/demo-config.yaml eval context         # lore_context latency (p50/p95/p99) and bundle size; exit 1 if p95 ≥ 300 ms
lore --config /path/to/demo-config.yaml demo reset           # delete every demo-tagged node again
```

The same check runs in the test suite: `go test ./internal/demo` seeds a throwaway
(testcontainers) PostgreSQL and fails if full-text-only recall@5 drops below 0.85. With a local Ollama
serving bge-m3, `LORE_DEMO_OLLAMA=http://127.0.0.1:11434 go test ./internal/demo -run Hybrid -v` also
measures hybrid search.

Results on the demo dataset (bge-m3 via Ollama):

| Run | recall@5 | MRR@10 | hit@1 |
|-----|----------|--------|-------|
| hybrid (FTS + vectors, RRF k=60) | 0.973 | 0.909 | 0.865 |
| `--fts-only` (degraded) | 0.919 | 0.785 | 0.676 |

Full-text search misses the cross-language queries (e.g. a Russian question about an English commit
convention) and synonyms it cannot stem ("Postgres"/"Mongo" vs "PostgreSQL"/"MongoDB"); vectors recover
all but one of them.

When a search misses in practice, reproduce it with a demo node and add the query here, then rerun
`lore eval`. Keep titles in `expect` in sync with `internal/demo/dataset.go`.
