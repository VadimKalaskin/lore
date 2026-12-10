-- name: InsertEdge :exec
INSERT INTO edges (id, type, from_id, to_id, attrs, created_by)
VALUES (@id, @type, @from_id, @to_id, @attrs, @created_by)
ON CONFLICT (type, from_id, to_id) DO NOTHING;

-- name: ListEdgesOf :many
SELECT * FROM edges
WHERE from_id = @node_id OR to_id = @node_id
ORDER BY created_at, id;

-- name: ListEdgesAmong :many
SELECT * FROM edges
WHERE from_id = ANY(@ids::uuid[]) AND to_id = ANY(@ids::uuid[])
  AND (cardinality(@types::text[]) = 0 OR type = ANY(@types::text[]))
ORDER BY created_at, id;

-- name: Walk :many
-- Breadth-first walk over stored edges plus virtual belongs_to edges
-- (node -> component or project, component -> project), both directions.
WITH RECURSIVE links AS (
  SELECT e.from_id, e.to_id FROM edges e
  WHERE cardinality(@types::text[]) = 0 OR e.type = ANY(@types::text[])
  UNION ALL
  SELECT n.id, coalesce(n.component_id, n.project_id) FROM nodes n
  WHERE @with_belongs_to::bool AND coalesce(n.component_id, n.project_id) IS NOT NULL
),
walk(id, depth) AS (
  SELECT @root::uuid, 0
  UNION
  SELECT CASE WHEN l.from_id = w.id THEN l.to_id ELSE l.from_id END, w.depth + 1
  FROM walk w
  JOIN links l ON l.from_id = w.id OR l.to_id = w.id
  WHERE w.depth < @max_depth::int
)
SELECT id::uuid AS id, min(depth)::int AS depth
FROM walk
GROUP BY id
ORDER BY min(depth), id
LIMIT @lim;

-- name: ContradictionsTouching :many
SELECT * FROM edges
WHERE type = 'contradicts' AND (from_id = ANY(@ids::uuid[]) OR to_id = ANY(@ids::uuid[]))
ORDER BY created_at, id;

-- name: ListEdgesBetweenActive :many
-- Edges whose ends are both active (lore export md).
SELECT e.* FROM edges e
JOIN nodes f ON f.id = e.from_id AND f.status = 'active'
JOIN nodes t ON t.id = e.to_id AND t.status = 'active'
ORDER BY e.id;
