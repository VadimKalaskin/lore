# Search evaluation

`queries.yaml` is the golden set for success criteria S4 and S5: 38 RU/EN queries
over the real database, each with the node titles (or ids) a good search must return.

```bash
lore eval                 # recall@5, MRR@10, hit@1; lists imperfect queries with their top 5; exit 1 if recall@5 < 0.8
lore eval --fts-only      # the same without vectors (what agents get while Ollama is down)
lore eval context         # lore_context latency (p50/p95/p99) and bundle size; exit 1 if p95 ≥ 300 ms
```

Results on 2026-10-19 (69 nodes, bge-m3 via Ollama on Apple Silicon):

| Run | recall@5 | MRR@10 | hit@1 |
|-----|----------|--------|-------|
| hybrid (FTS + vectors, RRF k=60) | 0.974 | 0.808 | 0.684 |
| `--fts-only` (degraded) | 0.684 | 0.651 | 0.605 |

`lore eval context` (detail auto): 145 calls, p50 37 ms, p95 49 ms, max 61 ms; largest bundle 740 of 4000
tokens, 10.9 items per bundle (`--fts-only`: p95 ≈ 11 ms). `--detail l1` shows the same 10.9 items: today's data
does not fill the budget, so the "auto fits 2× more" criterion is checked by `TestContextAutoFitsTwiceL1`
(auto 89 items vs l1 43 at 4000 tokens; docs/OPEN_QUESTIONS.md 33).

When a real search misses, add the query here with the node it should have found, then rerun `lore eval`.
