-- Core knowledge-graph schema. Rationale: docs/adr/0001-schema.md.

-- +goose Up
CREATE TABLE nodes (
  id               uuid PRIMARY KEY,
  kind             text NOT NULL CHECK (kind IN (
                     'project', 'component', 'decision', 'convention', 'plan', 'change',
                     'note', 'term', 'ticket', 'commit', 'source')),
  title            text NOT NULL CHECK (btrim(title) <> ''),
  body             text NOT NULL DEFAULT '',
  status           text NOT NULL DEFAULT 'active' CHECK (status IN (
                     'draft', 'active', 'superseded', 'archived', 'rejected')),
  project_id       uuid REFERENCES nodes (id),
  component_id     uuid REFERENCES nodes (id),
  tags             text[] NOT NULL DEFAULT '{}',
  attrs            jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attrs) = 'object'),
  confidence       real CHECK (confidence BETWEEN 0 AND 1),
  -- Verbatim quote that justifies a draft (lore_propose, extractors).
  evidence         text NOT NULL DEFAULT '',
  -- A draft that proposes an update of an existing node instead of a new one.
  update_of        uuid REFERENCES nodes (id) ON DELETE SET NULL,
  created_by       text NOT NULL,
  version          int NOT NULL DEFAULT 1 CHECK (version >= 1),
  valid_from       timestamptz NOT NULL DEFAULT now(),
  valid_to         timestamptz,
  embedding        vector(1024),
  embedding_status text NOT NULL DEFAULT 'pending' CHECK (embedding_status IN ('pending', 'done', 'failed')),
  tsv              tsvector GENERATED ALWAYS AS (
                     setweight(to_tsvector('russian', coalesce(title, '')), 'A') ||
                     setweight(to_tsvector('english', coalesce(title, '')), 'A') ||
                     setweight(to_tsvector('russian', coalesce(attrs ->> 'rule', '') || ' ' || coalesce(attrs ->> 'decision', '')), 'B') ||
                     setweight(to_tsvector('english', coalesce(attrs ->> 'rule', '') || ' ' || coalesce(attrs ->> 'decision', '')), 'B') ||
                     setweight(to_tsvector('russian', coalesce(body, '')), 'B') ||
                     setweight(to_tsvector('english', coalesce(body, '')), 'B')
                   ) STORED,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  CHECK (component_id IS NULL OR project_id IS NOT NULL),
  CHECK (kind <> 'project' OR (project_id IS NULL AND component_id IS NULL)),
  CHECK (kind <> 'component' OR (project_id IS NOT NULL AND component_id IS NULL))
);

CREATE INDEX nodes_tsv_idx ON nodes USING gin (tsv);
CREATE INDEX nodes_embedding_idx ON nodes USING hnsw (embedding vector_cosine_ops);
CREATE INDEX nodes_kind_status_project_idx ON nodes (kind, status, project_id);
CREATE INDEX nodes_project_idx ON nodes (project_id);
CREATE INDEX nodes_component_idx ON nodes (component_id);
CREATE INDEX nodes_title_trgm_idx ON nodes USING gin (lower(title) gin_trgm_ops);
CREATE INDEX nodes_embedding_pending_idx ON nodes (created_at) WHERE embedding_status = 'pending';
CREATE UNIQUE INDEX nodes_commit_hash_uq ON nodes ((attrs ->> 'hash')) WHERE kind = 'commit';
CREATE UNIQUE INDEX nodes_ticket_key_uq ON nodes ((attrs ->> 'key')) WHERE kind = 'ticket';
CREATE UNIQUE INDEX nodes_project_slug_uq ON nodes ((attrs ->> 'slug')) WHERE kind = 'project';
CREATE UNIQUE INDEX nodes_component_path_uq ON nodes (project_id, (attrs ->> 'path')) WHERE kind = 'component';
CREATE UNIQUE INDEX nodes_source_uri_uq ON nodes ((attrs ->> 'uri')) WHERE kind = 'source';

-- belongs_to is virtual (derived from project_id/component_id) and never stored.
CREATE TABLE edges (
  id         uuid PRIMARY KEY,
  type       text NOT NULL CHECK (type IN (
               'supersedes', 'relates_to', 'depends_on', 'implements', 'affects', 'derived_from', 'contradicts')),
  from_id    uuid NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
  to_id      uuid NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
  attrs      jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(attrs) = 'object'),
  created_by text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (type, from_id, to_id),
  CHECK (from_id <> to_id)
);
CREATE INDEX edges_from_idx ON edges (from_id, type);
CREATE INDEX edges_to_idx ON edges (to_id, type);

-- Nodes without the heavy embedding and tsv columns; all reads go through it.
CREATE VIEW node_rows AS
SELECT id, kind, title, body, status, project_id, component_id, tags, attrs, confidence,
       evidence, update_of, created_by, version, valid_from, valid_to, embedding_status,
       created_at, updated_at
FROM nodes;

-- Append-only history: one full snapshot per node version.
CREATE TABLE node_versions (
  id         bigserial PRIMARY KEY,
  node_id    uuid NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
  version    int NOT NULL,
  snapshot   jsonb NOT NULL,
  reason     text NOT NULL,
  changed_by text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (node_id, version)
);

-- +goose StatementBegin
CREATE FUNCTION node_versions_forbid_update() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'node_versions is append-only';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER node_versions_append_only
  BEFORE UPDATE ON node_versions
  FOR EACH ROW EXECUTE FUNCTION node_versions_forbid_update();

-- Background jobs: embed, extract_session, import_doc.
CREATE TABLE ingest_jobs (
  id         bigserial PRIMARY KEY,
  type       text NOT NULL,
  payload    jsonb NOT NULL DEFAULT '{}',
  status     text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed')),
  attempts   int NOT NULL DEFAULT 0,
  last_error text,
  run_after  timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ingest_jobs_ready_idx ON ingest_jobs (run_after) WHERE status = 'queued';

-- Incremental cursors (last seen commit per repo and similar).
CREATE TABLE sync_state (
  source     text PRIMARY KEY,
  cursor     text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE sync_state;
DROP TABLE ingest_jobs;
DROP TRIGGER node_versions_append_only ON node_versions;
DROP FUNCTION node_versions_forbid_update();
DROP TABLE node_versions;
DROP VIEW node_rows;
DROP TABLE edges;
DROP TABLE nodes;
