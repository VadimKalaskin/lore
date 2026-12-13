-- +goose Up
-- Match the worker's LIMIT query so it need not sort the backlog on every batch.
-- The created_at index still serves the oldest-pending health check.
CREATE INDEX nodes_embedding_priority_idx
    ON nodes ((status = 'active') DESC, created_at, id)
    WHERE embedding_status = 'pending';

-- +goose Down
DROP INDEX nodes_embedding_priority_idx;
