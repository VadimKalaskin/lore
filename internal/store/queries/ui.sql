-- Read models for the web UI (P5): node lists, graph, timeline, projects
-- map, review inbox and health report. Rationale: docs/adr/0005-ui-read-models.md.

-- name: ListNodePage :many
-- Filtered node list without body, keyset-paginated. @sort is one of
-- updated_at (desc), updated_asc, created_at (desc), title (asc); the cursor
-- is the sort key of the last row plus its id.
SELECT n.id, n.kind, n.title, n.summary, n.status, n.project_id, n.component_id, n.tags, n.attrs,
       n.version, n.valid_from, n.created_at, n.updated_at
FROM nodes n
WHERE n.kind = ANY(@kinds::text[])
  AND n.status = ANY(@statuses::text[])
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id)::uuid
       OR (@with_global::bool AND n.project_id IS NULL))
  AND (sqlc.narg(updated_before)::timestamptz IS NULL OR n.updated_at < sqlc.narg(updated_before)::timestamptz)
  AND (sqlc.narg(updated_after)::timestamptz IS NULL OR n.updated_at >= sqlc.narg(updated_after)::timestamptz)
  AND (sqlc.narg(after_id)::uuid IS NULL OR CASE @sort::text
        WHEN 'title' THEN (n.title, n.id) > (sqlc.narg(after_title)::text, sqlc.narg(after_id)::uuid)
        WHEN 'created_at' THEN (n.created_at, n.id) < (sqlc.narg(after_time)::timestamptz, sqlc.narg(after_id)::uuid)
        WHEN 'updated_asc' THEN (n.updated_at, n.id) > (sqlc.narg(after_time)::timestamptz, sqlc.narg(after_id)::uuid)
        ELSE (n.updated_at, n.id) < (sqlc.narg(after_time)::timestamptz, sqlc.narg(after_id)::uuid)
      END)
ORDER BY
  CASE WHEN @sort::text = 'title' THEN n.title END ASC,
  CASE WHEN @sort::text = 'created_at' THEN n.created_at END DESC,
  CASE WHEN @sort::text = 'updated_asc' THEN n.updated_at END ASC,
  CASE WHEN @sort::text NOT IN ('title', 'created_at', 'updated_asc') THEN n.updated_at END DESC,
  CASE WHEN @sort::text IN ('title', 'updated_asc') THEN n.id END ASC,
  CASE WHEN @sort::text NOT IN ('title', 'updated_asc') THEN n.id END DESC
LIMIT @lim;

-- name: CountNodePage :one
-- Same filters as ListNodePage, without the cursor.
SELECT count(*)::int AS n
FROM nodes n
WHERE n.kind = ANY(@kinds::text[])
  AND n.status = ANY(@statuses::text[])
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id)::uuid
       OR (@with_global::bool AND n.project_id IS NULL))
  AND (sqlc.narg(updated_before)::timestamptz IS NULL OR n.updated_at < sqlc.narg(updated_before)::timestamptz)
  AND (sqlc.narg(updated_after)::timestamptz IS NULL OR n.updated_at >= sqlc.narg(updated_after)::timestamptz);

-- name: CountNodesByProject :many
SELECT project_id::uuid AS project_id, kind, status, count(*)::int AS n
FROM nodes
WHERE project_id IS NOT NULL
GROUP BY project_id, kind, status;

-- name: CountEdgesByType :many
SELECT type, count(*)::int AS n FROM edges GROUP BY type ORDER BY type;

-- name: OldestPendingEmbedding :one
SELECT created_at FROM nodes WHERE embedding_status = 'pending' ORDER BY created_at LIMIT 1;

-- name: JobStats :many
-- Per job type: queue sizes, jobs finished since @since, the oldest queued
-- job ('epoch' when none) and the error of the latest failed job.
SELECT type,
       count(*) FILTER (WHERE status = 'queued')::int AS queued,
       count(*) FILTER (WHERE status = 'running')::int AS running,
       count(*) FILTER (WHERE status = 'failed')::int AS failed,
       count(*) FILTER (WHERE status = 'done' AND updated_at >= @since::timestamptz)::int AS done_recent,
       coalesce(min(created_at) FILTER (WHERE status = 'queued'), 'epoch')::timestamptz AS oldest_queued,
       coalesce((array_agg(last_error ORDER BY updated_at DESC) FILTER (WHERE status = 'failed'))[1], '')::text AS last_error
FROM ingest_jobs
GROUP BY type
ORDER BY type;

-- name: ListSyncState :many
SELECT source, cursor, updated_at FROM sync_state WHERE source LIKE @prefix::text || '%' ORDER BY source;

-- name: SourceUpdates :many
-- Every imported document with its last change (Health: docs sync per path).
SELECT coalesce(attrs ->> 'uri', '')::text AS uri, updated_at FROM nodes WHERE kind = 'source';

-- name: ListEdgesOfType :many
SELECT * FROM edges WHERE type = @type ORDER BY created_at, id;

-- name: EdgesTouching :many
SELECT * FROM edges
WHERE (from_id = ANY(@ids::uuid[]) OR to_id = ANY(@ids::uuid[]))
  AND (cardinality(@types::text[]) = 0 OR type = ANY(@types::text[]))
ORDER BY created_at, id;

-- name: GraphNodes :many
-- Compact rows (no body, no attrs) for graph rendering.
SELECT id, kind, title, status, project_id, component_id, created_at, updated_at
FROM nodes
WHERE id = ANY(@ids::uuid[]);

-- name: ChildNodes :many
-- Nodes whose virtual belongs_to edge points at one of @ids, filtered.
SELECT id, kind, title, status, project_id, component_id, created_at, updated_at
FROM nodes
WHERE (component_id = ANY(@ids::uuid[]) OR (component_id IS NULL AND project_id = ANY(@ids::uuid[])))
  AND kind = ANY(@kinds::text[]) AND status = ANY(@statuses::text[])
ORDER BY updated_at DESC, id
LIMIT @lim;

-- name: NodeDegrees :many
-- All edges of each node in the whole graph: stored ones plus virtual
-- belongs_to in both directions.
SELECT i.id::uuid AS id,
       ((SELECT count(*) FROM edges e WHERE e.from_id = i.id OR e.to_id = i.id)
        + (SELECT count(*) FROM nodes c WHERE c.component_id = i.id OR (c.component_id IS NULL AND c.project_id = i.id))
        + (SELECT count(*) FROM nodes s WHERE s.id = i.id AND s.project_id IS NOT NULL))::int AS degree
FROM unnest(@ids::uuid[]) AS i(id);

-- name: TimelineCommitCounts :many
-- Commits per project (NULL = global) whose committed_at is in [from, to).
SELECT project_id, count(*)::int AS n
FROM nodes
WHERE kind = 'commit' AND status = 'active'
  AND nullif(attrs ->> 'committed_at', '')::timestamptz >= @from_at::timestamptz
  AND nullif(attrs ->> 'committed_at', '')::timestamptz < @to_at::timestamptz
  AND (@with_merges::bool OR coalesce((attrs ->> 'merge')::bool, false) = false)
GROUP BY project_id;

-- name: TimelineCommitBuckets :many
-- Commit counts of the given projects per date_trunc(@unit) bucket (UTC).
SELECT project_id, date_trunc(@unit::text, nullif(attrs ->> 'committed_at', '')::timestamptz, 'UTC')::timestamptz AS bucket,
       count(*)::int AS n
FROM nodes
WHERE kind = 'commit' AND status = 'active'
  AND project_id = ANY(@project_ids::uuid[])
  AND nullif(attrs ->> 'committed_at', '')::timestamptz >= @from_at::timestamptz
  AND nullif(attrs ->> 'committed_at', '')::timestamptz < @to_at::timestamptz
  AND (@with_merges::bool OR coalesce((attrs ->> 'merge')::bool, false) = false)
GROUP BY project_id, bucket
ORDER BY project_id, bucket;

-- name: TimelineCommits :many
-- Commit items of the given projects (and the global lane when
-- @with_global), newest first; files are left out.
SELECT id, title, status, project_id, component_id, (attrs - 'files')::jsonb AS attrs,
       nullif(attrs ->> 'committed_at', '')::timestamptz AS at
FROM nodes
WHERE kind = 'commit' AND status = 'active'
  AND (project_id = ANY(@project_ids::uuid[]) OR (@with_global::bool AND project_id IS NULL))
  AND nullif(attrs ->> 'committed_at', '')::timestamptz >= @from_at::timestamptz
  AND nullif(attrs ->> 'committed_at', '')::timestamptz < @to_at::timestamptz
  AND (@with_merges::bool OR coalesce((attrs ->> 'merge')::bool, false) = false)
ORDER BY at DESC, id
LIMIT @lim;

-- name: AffectsEdges :many
-- affects edges with what the map needs about both ends.
SELECT e.from_id, e.to_id, n.kind, n.status, n.project_id AS from_project_id,
       n.component_id AS from_component_id, n.valid_from,
       coalesce((n.attrs ->> 'breaking')::bool, false)::bool AS breaking,
       t.kind AS to_kind, t.project_id AS to_project_id
FROM edges e
JOIN nodes n ON n.id = e.from_id
JOIN nodes t ON t.id = e.to_id
WHERE e.type = 'affects'
ORDER BY n.valid_from DESC, e.from_id;

-- name: DraftDuplicates :many
-- Active nodes of the draft's kind and project that look like it: cosine
-- similarity of the stored embeddings or trigram similarity of the titles.
SELECT n.id, n.kind, n.title, n.status,
       greatest(
         CASE WHEN n.embedding IS NOT NULL AND d.embedding IS NOT NULL
              THEN 1 - (n.embedding <=> d.embedding) ELSE 0 END,
         similarity(lower(n.title), lower(d.title)))::real AS similarity
FROM nodes d
JOIN nodes n ON n.kind = d.kind AND n.status = 'active' AND n.id <> d.id
            AND n.project_id IS NOT DISTINCT FROM d.project_id
WHERE d.id = @draft_id
  AND ((n.embedding IS NOT NULL AND d.embedding IS NOT NULL
        AND 1 - (n.embedding <=> d.embedding) >= @min_cosine::real)
       OR similarity(lower(n.title), lower(d.title)) >= @min_trigram::real)
ORDER BY similarity DESC, n.id
LIMIT 5;
