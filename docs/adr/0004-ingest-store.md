# ADR-0004: Store support for ingestion and review (P4)

- Status: accepted
- Date: 2026-10-19
- Phase: P4

## Context

P4 adds a git poller with cursors, a background job queue for LLM extraction, drafts
with evidence and a review queue. ADR-0001 already created `sync_state`, `ingest_jobs`, `nodes.evidence`
and `nodes.update_of`, but `internal/store` had no queries for them. Store is shared with P3 and P5, so
the additions go in one small commit.

## Decision

No migration: only new queries in `internal/store/queries/ingest.sql` (sqlc → `dbq/ingest.sql.go`) and
thin wrappers in `internal/store/ingest.go`.

1. **Cursors**: `Cursor` / `SetCursor` over `sync_state` (`git:<repo path>`, `extract:<uri>` …).
   `IncrementCounter` is an atomic upsert-increment on the same table; the extractor's `daily_limit`
   uses one counter per day (`extract:count:YYYY-MM-DD`), so the CLI and the daemon share the budget.
2. **Queue**: `EnqueueJob`, `ClaimJob` (`FOR UPDATE SKIP LOCKED`, earlier types in the list first, attempts
   +1), `FinishJob`, `RetryJob` (back to `queued` with `run_after`), `DeferJob` (the same but the attempt
   is not counted — used when a limit, not an error, stops a job), `FailJob`, `RequeueStaleJobs` (jobs a
   crashed worker left `running`), `PendingJobs` (payload containment, to avoid enqueuing twice).
   Retry policy and handlers live in `internal/queue`, not in SQL. P3 may reuse the queue for `embed`.
3. **Lookups**: `CommitByHash`, `TicketByKey` (unique indexes already exist), `DerivedFrom` (sources of
   a draft for the review screen).
4. **Review queue**: `Drafts` / `CountDrafts` (status `draft`, oldest first).
5. **Rejected quotes**: `Evidence` returns every non-empty `evidence` with its node's status and project.
   The service hashes a normalised form (lower case, collapsed whitespace, unified quotes) in Go. A
   rejected quote is never proposed again anywhere; any other known quote (pending, approved, applied,
   merged) is skipped within the same project, so re-running a source creates no duplicates while the
   same rule can still be proposed for another project. Normalising in Go avoids depending on the
   database locale for `lower()` of Cyrillic. A generated `evidence_hash` column was considered but
   would change `node_rows` and need a migration while P3 also migrates.

Review outcomes reuse existing statuses: approve = `draft → active`; reject = `rejected`; a draft that was
applied as an update of an existing node (`update_of`) or merged into another node also becomes
`rejected`, with the reason (`applied to <id>` / `merged into <id>`) in `node_versions`. That keeps it out
of search and context and keeps its quote in the "already proposed" set, without a new status value.

## Alternatives

- **New status `merged`**: clearer in the DB, but needs a migration and touches every status filter.
- **Separate `review_log` table**: more structure than one user needs; `node_versions` already records
  who did what and why.
- **Hashing evidence in SQL**: locale-dependent normalisation; rejected (see 5).

## Consequences

- `Evidence` loads all quotes per extraction job; fine at tens of thousands of nodes, revisit if slow.
- Other phases get the queue and cursor helpers for free.
