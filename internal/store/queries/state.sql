-- name: CountNodesByStatus :many
SELECT kind, status, count(*)::int AS n FROM nodes GROUP BY kind, status ORDER BY kind, status;

-- name: CountJobsByStatus :many
SELECT type, status, count(*)::int AS n FROM ingest_jobs GROUP BY type, status ORDER BY type, status;
