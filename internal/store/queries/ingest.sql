-- Queries for ingestion (P4): sync cursors, the job queue, drafts and the
-- review queue. Rationale: docs/adr/0004-ingest-store.md.

-- name: GetCursor :one
SELECT cursor FROM sync_state WHERE source = @source;

-- name: SetCursor :exec
INSERT INTO sync_state (source, cursor) VALUES (@source, @cursor)
ON CONFLICT (source) DO UPDATE SET cursor = excluded.cursor, updated_at = now();

-- name: IncrementCounter :one
-- Atomically bumps an integer counter kept in sync_state and returns the new value.
INSERT INTO sync_state (source, cursor) VALUES (@source, '1')
ON CONFLICT (source) DO UPDATE SET cursor = (sync_state.cursor::int + 1)::text, updated_at = now()
RETURNING cursor::int AS n;

-- name: EnqueueJob :one
INSERT INTO ingest_jobs (type, payload, run_after)
VALUES (@type, @payload, coalesce(sqlc.narg(run_after)::timestamptz, now()))
RETURNING id;

-- name: ClaimJob :one
-- Takes the next ready job of the given types (earlier types first) and marks it running.
UPDATE ingest_jobs SET status = 'running', attempts = attempts + 1, updated_at = now()
WHERE id = (
  SELECT j.id FROM ingest_jobs j
  WHERE j.status = 'queued' AND j.run_after <= now() AND j.type = ANY(@types::text[])
  ORDER BY array_position(@types::text[], j.type), j.run_after, j.id
  FOR UPDATE SKIP LOCKED
  LIMIT 1
)
RETURNING *;

-- name: FinishJob :exec
UPDATE ingest_jobs SET status = 'done', last_error = NULL, updated_at = now() WHERE id = @id;

-- name: RetryJob :exec
-- Puts a job back into the queue (failed attempt or deferred by a limit).
UPDATE ingest_jobs SET status = 'queued', last_error = sqlc.narg(last_error), run_after = @run_after, updated_at = now()
WHERE id = @id;

-- name: DeferJob :exec
-- Like RetryJob but does not count the attempt (daily limit reached).
UPDATE ingest_jobs SET status = 'queued', attempts = greatest(attempts - 1, 0), run_after = @run_after, updated_at = now()
WHERE id = @id;

-- name: FailJob :exec
UPDATE ingest_jobs SET status = 'failed', last_error = @last_error, updated_at = now() WHERE id = @id;

-- name: RequeueStaleJobs :execrows
-- Jobs left running by a crashed worker go back to the queue.
UPDATE ingest_jobs SET status = 'queued', updated_at = now()
WHERE status = 'running' AND updated_at < @before::timestamptz;

-- name: CountPendingJobs :one
SELECT count(*)::int AS n FROM ingest_jobs
WHERE status IN ('queued', 'running') AND type = @type AND payload @> @payload::jsonb;

-- name: GetCommitByHash :one
SELECT * FROM node_rows WHERE kind = 'commit' AND attrs ->> 'hash' = @hash::text;

-- name: GetTicketByKey :one
SELECT * FROM node_rows WHERE kind = 'ticket' AND attrs ->> 'key' = @key::text;

-- name: ListDrafts :many
SELECT * FROM node_rows WHERE status = 'draft' ORDER BY created_at, id LIMIT @lim;

-- name: CountDrafts :one
SELECT count(*)::int AS n FROM nodes WHERE status = 'draft';

-- name: ListEvidence :many
-- Every quote ever attached to a node (drafts, rejected, approved) with its
-- status and project; the extractor skips quotes it has proposed before.
SELECT evidence, status, project_id FROM nodes WHERE evidence <> '';

-- name: DerivedFromSources :many
-- Source nodes a node was derived from.
SELECT n.* FROM edges e JOIN node_rows n ON n.id = e.to_id
WHERE e.type = 'derived_from' AND e.from_id = @node_id
ORDER BY n.created_at, n.id;

-- name: ListFailedJobs :many
SELECT id, type, attempts, payload, coalesce(last_error, '')::text AS last_error, created_at, updated_at
FROM ingest_jobs WHERE status = 'failed' ORDER BY updated_at DESC, id DESC LIMIT @lim;

-- name: RetryFailedJobs :execrows
-- Puts failed jobs (all when ids is NULL) back into the queue with a fresh
-- attempt budget.
UPDATE ingest_jobs SET status = 'queued', attempts = 0, last_error = NULL, run_after = now(), updated_at = now()
WHERE status = 'failed' AND (sqlc.narg(ids)::bigint[] IS NULL OR id = ANY(sqlc.narg(ids)::bigint[]));

-- name: DeleteFailedJobs :execrows
-- Forgets failed jobs (all when ids is NULL).
DELETE FROM ingest_jobs
WHERE status = 'failed' AND (sqlc.narg(ids)::bigint[] IS NULL OR id = ANY(sqlc.narg(ids)::bigint[]));
