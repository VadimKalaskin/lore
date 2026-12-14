-- Team activity from commits (ADR-0010): who changed what, where, lately.

-- name: RecentCommits :many
-- Non-merge commits committed at or after @since, newest first; all
-- projects when project_id is NULL.
SELECT id, title, project_id, component_id, attrs,
       nullif(attrs ->> 'committed_at', '')::timestamptz AS at
FROM nodes
WHERE kind = 'commit' AND status = 'active'
  AND (sqlc.narg(project_id)::uuid IS NULL OR project_id = sqlc.narg(project_id)::uuid)
  AND nullif(attrs ->> 'committed_at', '')::timestamptz >= @since::timestamptz
  AND coalesce((attrs ->> 'merge')::bool, false) = false
ORDER BY at DESC, id
LIMIT @lim;
