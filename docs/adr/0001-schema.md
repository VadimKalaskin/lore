# ADR-0001: Knowledge-graph schema

- Status: accepted
- Date: 2026-10-19
- Phase: P1

## Context
 gives a schema sketch and asks the P1 agent to fix the final version. Requirements that
shape it: one PostgreSQL 17 database (no Apache AGE), graph via plain tables and recursive CTEs, full-text
search in Russian and English, pgvector embeddings (P3), append-only history, transactional
supersede, and the default "only `active` is visible" rule.

## Decision

Migration `migrations/00002_schema.sql` (goose, embedded). Tables:

| Table | Purpose |
|-------|---------|
| `nodes` | All node kinds in one table; common fields as columns, kind-specific fields in `attrs jsonb` |
| `edges` | Stored directed edges, unique on `(type, from_id, to_id)` |
| `node_versions` | Append-only full snapshots, one row per version |
| `ingest_jobs` | Background job queue (used from P3/P4) |
| `sync_state` | Incremental cursors (git poller, P4) |
| view `node_rows` | `nodes` without `embedding` and `tsv`; every read goes through it |

Details beyond the sketch:

1. **CHECK constraints for enums** (`kind`, `status`, `embedding_status`, edge `type`) instead of PG enums:
   adding a value is a one-line migration and does not need `ALTER TYPE`. Shape checks: `title` not blank,
   `attrs` is an object, `component_id` implies `project_id`, projects have no parent, components have a
   project but no component.
2. **`attrs` validation lives in Go** (`domain.NormalizeAttrs`): one struct per kind, unknown fields
   rejected, enums checked, defaults applied (`enforcement=should`, `plan_status=active`,
   `change_type=behavior`, `note_type=fact`, `rule` = title). Convention attrs gain the optional `key`
   used for overrides; commit attrs gain `merge`.
3. **Two extra node columns**: `evidence text` (verbatim quote of a draft, `lore_propose`) and
   `update_of uuid` (a draft that proposes updating an existing node). They are first-class because the
   review queue filters and dedups on them (rejected quotes are compared by hash in P4).
4. **`belongs_to` is never stored**: `project_id`/`component_id` are the only source of truth; the
   store synthesises virtual edges in `lore_get` and `lore_neighbors` (zero edge id). The edge `type`
   CHECK excludes it. `supersedes` is only created by the supersede operation, never as a plain link.
5. **Edge kind rules** ( table) are enforced in Go (`domain.ValidateLink`) when links are written, not in
   SQL, so errors can explain how to fix the call.
6. **`tsv`** is a generated column: `russian` + `english` configs over title (weight A), `attrs.rule` +
   `attrs.decision` (B) and body (B). Search ORs query words and ranks with `ts_rank_cd`.
7. **Unique partial indexes**: commit `hash`, ticket `key`, project `slug` (sketch) plus component
   `(project_id, path)` and source `uri` for idempotent scans and imports. A trigram index on
   `lower(title)` backs the cheap duplicate check used until vector dedup (P3).
8. **History**: every write inserts `node_versions(node_id, version, snapshot, reason, changed_by)` in the
   same transaction; the snapshot is `to_jsonb(node_rows)` (no embedding). A trigger rejects `UPDATE` on
   `node_versions`; `DELETE` is allowed only through `ON DELETE CASCADE` from `lore purge`.
9. **Supersede** runs in one transaction: lock old row, require `status=active` and the same kind, insert the
   new node (v1), insert `supersedes new → old`, set old `status=superseded, valid_to=now()`, version +1.
10. **IDs** are UUIDv7 generated in Go (`google/uuid`), so they sort by creation time.
11. **Re-embedding**: an update that changes title or body resets `embedding` to NULL and
    `embedding_status` to `pending`, so the P3 worker picks it up.

Code layout: SQL lives only in `internal/store/queries/*.sql`, compiled by sqlc into `internal/store/dbq`;
`internal/store` wraps transactions and maps rows to `internal/domain` types. Business rules (scope
resolution, dedup, patch merging, context bundle) live in `internal/service`, which the CLI, MCP and REST
share — `internal/service` is the "services" layer refers to.

## Alternatives

- **Table per kind** — typed columns, but every graph query and FTS would union eleven tables; rejected.
- **PG enum types** — stricter, but painful to evolve; CHECK constraints give the same safety.
- **Storing `belongs_to` edges** — duplicates `project_id` and can drift; the spec forbids it.
- **Evidence in `attrs`** — would mix review metadata with the kind's own schema and break strict attrs
  validation; rejected in favour of columns.
- **ORM / goose Go migrations** — excluded by.

## Consequences

- Adding a kind or edge type needs a migration (CHECK) plus a Go struct; both are small and explicit.
- `SELECT *` from `nodes` is never used; reads go through `node_rows` and stay cheap even with 1024-dim vectors.
- The schema already has `ingest_jobs`, `sync_state` and the HNSW index, so P3/P4 add code, not tables.
