# ADR-0005: Read models and optimistic concurrency for the web UI (P5)

- Status: accepted (pending user review of the P5 branch)
- Date: 2026-10-19
- Phase: P5

## Context

P5 implements the REST contract of `docs/api.md` and the screens of. The contract needs reads
that the store did not have (filtered and keyset-paginated node lists, graph expansion with degrees, timeline
commit counts and buckets, the projects map, the inbox with duplicate scores, the health report) and an
optional `expected_version` on update/supersede/archive (api.md). `internal/store` is
shared with the other phases, so the additions are recorded here. Implementing the contract also surfaced a
few places where `docs/api.md` is silent or disagrees with a later decision; they are settled below.

## Decision

1. **No migration.** New sqlc queries live in `internal/store/queries/ui.sql` (→ `dbq/ui.sql.go`) with thin
   wrappers in `internal/store/ui.go`; generated row types are re-exported as aliases so services do not import
   `dbq`. Queries select no `body` except where the screen shows it.
2. **Keyset pagination** for `GET /nodes`: one query orders by `updated_at`/`created_at`/`title` plus `id` and
   continues after `(sort key, id)`; the cursor is base64 JSON of that key and the sort, so new rows never
   duplicate items. History and the inbox are small and paginate in Go with the same opaque-cursor shape.
3. **`expected_version`**: `store.CheckVersion` runs inside the update mutator, i.e. under the row lock taken by
   `UpdateNode`, and `store.SupersedeVersion` checks the locked old node. A mismatch is a
   `*store.VersionConflictError` (it `Is` `store.ErrConflict`). MCP passes no version, so its behaviour and
   goldens are unchanged.
4. **Error classes**: service errors stay `ErrInvalid` (MCP shows them as tool errors with the same text) and
   are additionally tagged `service.ErrNotFound` / `service.ErrConflict` without changing the message, so REST
   can answer 404 / 409 (api.md).
5. **Graph walk** (`GET /graph`) is a breadth-first walk in Go, one round of queries per hop
   (`EdgesTouching`, `ChildNodes` for virtual `belongs_to`, `GraphNodes`), that **only passes through nodes
   matching the kind and status filters** (the focus node is always kept). api.md says "traverse, then
   filter"; filtering first keeps hidden commits from pulling in tickets two hops away that would then float
   unconnected. `degree` comes from `NodeDegrees` (stored edges plus virtual `belongs_to` both ways).
6. **Review merge** (`POST /review/{id}:merge`) without `patch` keeps the service behaviour decided in P4
   (ADR-0004): the draft body is appended to the target. With `patch` the patch is applied
   instead of the append. api.md said "without patch the target content is unchanged"; ADR-0004 is later
   and was approved by the user, so it wins and api.md is annotated.
7. **Times** in REST responses are rewritten to UTC with second precision at encoding time (api.md); the
   database returns local times with microseconds. Opaque cursors keep full precision.
8. **`lore serve --no-workers`** serves MCP, REST and the UI without the embed and job-queue workers, so a
   second instance (screenshots, UI development) can share the database with the launchd daemon without
   running extraction jobs twice.

## Alternatives

- **Offset pagination**: simpler, but duplicates or skips items when drafts are added while paging.
- **Checking `expected_version` before the update** (outside the lock): racy; an agent could write between the
  check and the update.
- **A recursive CTE for the UI graph** (like `lore_neighbors`): it cannot cheaply rank by kind priority and
  recency or skip filtered nodes during the walk; with depth ≤ 2 two rounds of indexed queries are faster.
- **Custom JSON time type on every struct**: invasive across `domain`; one encoding pass in `internal/api` is
  local to the transport.

## Consequences

- Every endpoint of api.md answers in < 300 ms on the real database (≈ 4000 nodes, 3500 commits); the
  slowest is the inbox (~100–140 ms for 120 drafts: one duplicate query per draft on the page).
- The inbox loads all drafts to filter by source type; fine while the queue is in the hundreds (the extractor's
  `daily_limit` bounds it), revisit if it grows to thousands.
