-- name: InsertNode :exec
INSERT INTO nodes (
  id, kind, title, body, status, project_id, component_id, tags, attrs,
  confidence, evidence, update_of, created_by, summary
) VALUES (
  @id, @kind, @title, @body, @status, @project_id, @component_id, @tags, @attrs,
  @confidence, @evidence, @update_of, @created_by, @summary
);

-- name: GetNode :one
SELECT * FROM node_rows WHERE id = @id;

-- name: LockNode :one
SELECT version, status, kind FROM nodes WHERE id = @id FOR UPDATE;

-- name: UpdateNode :exec
UPDATE nodes SET
  title            = @title,
  body             = @body,
  summary          = @summary,
  status           = @status,
  tags             = @tags,
  attrs            = @attrs,
  valid_to         = @valid_to,
  project_id       = sqlc.narg(project_id),
  component_id     = sqlc.narg(component_id),
  embedding_status = CASE WHEN @reembed::bool THEN 'pending' ELSE embedding_status END,
  embedding        = CASE WHEN @reembed::bool THEN NULL ELSE embedding END,
  version          = version + 1,
  updated_at       = now()
WHERE id = @id;

-- name: InsertNodeVersion :exec
INSERT INTO node_versions (node_id, version, snapshot, reason, changed_by)
SELECT n.id, n.version, to_jsonb(n.*), @reason, @changed_by
FROM node_rows n
WHERE n.id = @node_id;

-- name: ListNodeVersions :many
SELECT version, snapshot, reason, changed_by, created_at
FROM node_versions
WHERE node_id = @node_id
ORDER BY version;

-- name: GetNodesByIDs :many
SELECT * FROM node_rows WHERE id = ANY(@ids::uuid[]);

-- name: GetProjectBySlug :one
SELECT * FROM node_rows WHERE kind = 'project' AND attrs ->> 'slug' = @slug::text;

-- name: ListProjects :many
SELECT * FROM node_rows WHERE kind = 'project' ORDER BY attrs ->> 'slug';

-- name: ListComponents :many
SELECT * FROM node_rows WHERE kind = 'component' ORDER BY project_id, attrs ->> 'path';

-- name: GetComponentByPath :one
SELECT * FROM node_rows
WHERE kind = 'component' AND project_id = @project_id AND attrs ->> 'path' = @path::text;

-- name: GetSourceByURI :one
SELECT * FROM node_rows WHERE kind = 'source' AND attrs ->> 'uri' = @uri::text;

-- name: ListActiveConventions :many
-- Global conventions plus those of one project (all of its components).
SELECT * FROM node_rows
WHERE kind = 'convention' AND status = 'active'
  AND (project_id IS NULL OR project_id = sqlc.narg(project_id)::uuid)
ORDER BY created_at, id;

-- name: ListAllActiveConventions :many
SELECT * FROM node_rows
WHERE kind = 'convention' AND status = 'active'
ORDER BY created_at, id;

-- name: FindSimilarTitles :many
-- Cheap write-time duplicate check on titles (pg_trgm), used until vector
-- dedup lands in P3.
SELECT * FROM node_rows
WHERE kind = @kind AND status = 'active'
  AND project_id IS NOT DISTINCT FROM sqlc.narg(project_id)::uuid
  AND similarity(lower(title), lower(@title::text)) >= @min_similarity::real
ORDER BY similarity(lower(title), lower(@title::text)) DESC
LIMIT 5;

-- name: ListScoped :many
-- Active nodes of the given kinds visible from a project: its own, global
-- ones, and nodes of other projects linked to it with `affects`.
SELECT n.* FROM node_rows n
WHERE n.kind = ANY(@kinds::text[]) AND n.status = 'active'
  AND n.created_at >= @since::timestamptz
  AND (
    n.project_id IS NULL
    OR n.project_id = sqlc.narg(project_id)::uuid
    OR EXISTS (
      SELECT 1 FROM edges e JOIN nodes t ON t.id = e.to_id
      WHERE e.type = 'affects' AND e.from_id = n.id
        AND (t.id = sqlc.narg(project_id)::uuid OR t.project_id = sqlc.narg(project_id)::uuid)
    )
  )
ORDER BY n.updated_at DESC, n.id
LIMIT @lim;

-- name: AffectedProjectNodes :many
-- Node ids (among @ids) that have an `affects` edge to the project or one of its components.
SELECT DISTINCT e.from_id::uuid AS id FROM edges e JOIN nodes t ON t.id = e.to_id
WHERE e.type = 'affects' AND e.from_id = ANY(@ids::uuid[])
  AND (t.id = @project_id::uuid OR t.project_id = @project_id::uuid);

-- name: SearchFTS :many
SELECT n.id, n.kind, n.title, n.body, n.summary, n.status, n.project_id, n.component_id, n.attrs,
       n.created_at, n.updated_at,
       coalesce(p.attrs ->> 'slug', '')::text AS project_slug,
       ts_rank_cd(nd.tsv, q.query, 32)::real AS rank,
       -- Weight A is the title; B holds rule/decision and body (ADR-0001).
       (ts_filter(nd.tsv, '{b}') @@ q.query)::bool AS body_match,
       ts_headline('simple', left(n.body, 4000), q.query,
         'MaxFragments=1, MaxWords=30, MinWords=12, StartSel="", StopSel="", FragmentDelimiter=" … "')::text AS snippet
FROM nodes nd
JOIN node_rows n ON n.id = nd.id
LEFT JOIN nodes p ON p.id = n.project_id
-- Cyrillic words go through the russian config and the rest through english,
-- so each language's stopwords are dropped (an english-parsed "в" would
-- otherwise match every Russian document).
CROSS JOIN (
  SELECT websearch_to_tsquery('russian', @ru_text::text) || websearch_to_tsquery('english', @en_text::text) AS query
) q
WHERE nd.tsv @@ q.query
  AND n.status = ANY(@statuses::text[])
  AND (cardinality(@kinds::text[]) = 0 OR n.kind = ANY(@kinds::text[]))
  AND n.updated_at >= @since::timestamptz
ORDER BY rank DESC, n.id
LIMIT @lim;

-- name: DeleteNode :execrows
DELETE FROM nodes WHERE id = @id;

-- name: ListMissingSummaries :many
-- Nodes whose summary is still empty (backfill after migration 00003).
SELECT id, kind, body, attrs FROM nodes WHERE summary = '' ORDER BY id;

-- name: SetSummary :exec
-- One-time fill of a new field: no version bump, updated_at untouched.
UPDATE nodes SET summary = @summary WHERE id = @id AND summary = '';

-- name: ListActiveForExport :many
-- Every active node except the excluded kinds, in a stable order (lore export md).
SELECT * FROM node_rows
WHERE status = 'active' AND NOT (kind = ANY(@exclude_kinds::text[]))
ORDER BY id;
