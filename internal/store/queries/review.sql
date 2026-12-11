-- LLM inbox reviewer (ADR-0009): stored suggestions and the history of
-- closed drafts used for few-shot examples and `lore review eval`.

-- name: UpsertSuggestion :exec
-- A new suggestion replaces the previous one of the draft and clears its
-- applied/dismissed marks.
INSERT INTO review_suggestions (draft_id, verdict, confidence, reason, patch, merge_into, rescope_to, model, prompt_version)
VALUES (@draft_id, @verdict, @confidence, @reason, sqlc.narg(patch), sqlc.narg(merge_into), sqlc.narg(rescope_to), @model, @prompt_version)
ON CONFLICT (draft_id) DO UPDATE SET
  verdict = excluded.verdict, confidence = excluded.confidence, reason = excluded.reason, patch = excluded.patch,
  merge_into = excluded.merge_into, rescope_to = excluded.rescope_to, model = excluded.model,
  prompt_version = excluded.prompt_version, created_at = now(), applied_at = NULL, applied_by = NULL, dismissed_at = NULL;

-- name: GetSuggestion :one
SELECT * FROM review_suggestions WHERE draft_id = @draft_id;

-- name: ListSuggestions :many
SELECT * FROM review_suggestions WHERE draft_id = ANY(@ids::uuid[]);

-- name: MarkSuggestionApplied :exec
UPDATE review_suggestions SET applied_at = now(), applied_by = @applied_by WHERE draft_id = @draft_id;

-- name: DismissSuggestion :execrows
UPDATE review_suggestions SET dismissed_at = now() WHERE draft_id = @draft_id AND dismissed_at IS NULL;

-- name: DraftsWithoutSuggestion :many
-- Drafts the reviewer has not judged yet, oldest first.
SELECT n.* FROM node_rows n
WHERE n.status = 'draft'
  AND NOT EXISTS (SELECT 1 FROM review_suggestions s WHERE s.draft_id = n.id)
ORDER BY n.created_at, n.id
LIMIT @lim;

-- name: PendingAutoSuggestions :many
-- Suggestions of open drafts that were neither applied nor dismissed.
SELECT s.* FROM review_suggestions s
JOIN nodes n ON n.id = s.draft_id AND n.status = 'draft'
WHERE s.applied_at IS NULL AND s.dismissed_at IS NULL
ORDER BY s.created_at, s.draft_id
LIMIT @lim;

-- name: AppliedSuggestions :many
-- Recently applied suggestions of an actor prefix (auto-review history).
SELECT s.*, n.title, n.kind, n.status, n.project_id
FROM review_suggestions s
JOIN nodes n ON n.id = s.draft_id
WHERE s.applied_at IS NOT NULL AND s.applied_by LIKE @by_prefix::text || '%'
ORDER BY s.applied_at DESC, s.draft_id
LIMIT @lim;

-- name: CountSuggestions :many
SELECT s.verdict, count(*)::int AS n FROM review_suggestions s
JOIN nodes n ON n.id = s.draft_id AND n.status = 'draft'
WHERE s.applied_at IS NULL AND s.dismissed_at IS NULL
GROUP BY s.verdict ORDER BY s.verdict;

-- name: ClosedDraftDecisions :many
-- Review decisions on drafts proposed by ingestion or agents: every
-- "review: ..." version of a node whose first version was a draft, with the
-- draft as it was proposed (version 1). Labels come from the reason text
-- because a merge or an applied update also leaves the draft "rejected".
SELECT n.id, n.status, v1.snapshot AS proposed, v.version, v.reason, v.changed_by, v.created_at AS decided_at
FROM nodes n
JOIN node_versions v1 ON v1.node_id = n.id AND v1.version = 1 AND v1.snapshot ->> 'status' = 'draft'
JOIN node_versions v ON v.node_id = n.id AND v.version > 1 AND v.reason LIKE 'review: %'
WHERE n.created_at >= @since::timestamptz
ORDER BY n.id, v.version;

-- name: DeleteEdgesCreatedSince :execrows
-- Undo of a merge: drops the derived_from edges it copied to the target.
DELETE FROM edges
WHERE from_id = @from_id AND type = @type AND created_by = @created_by AND created_at >= @since::timestamptz
  AND to_id = ANY(@to_ids::uuid[]);
