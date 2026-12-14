# REST API v1 — contract between the daemon and the web UI

- Status: **stable within 0.x**; implemented in `internal/api`. Clarifications made while implementing
  are marked _P5 note_ and recorded in ADR-0005.
- P7 (ADR-0006) added kind `commitment`, `GET /api/v1/commitments`, commitment
  enums in `/meta` and a `commitments` section in `/health/report`; marked _P7_.
- REST field names mirror the MCP tools and are never renamed.
- Changing this document = a commit that touches both `docs/api.md` and the code, with a CHANGELOG entry.
  Removing or renaming a field needs an ADR.

## Contents

1. [Conventions](#1-conventions) — transport, security, types, errors, pagination
2. [MCP mirror](#2-mcp-mirror) — one endpoint per MCP tool
3. [Nodes: list, history, diff, archive](#3-nodes-list-history-diff-archive) — node page
4. [Graph](#4-graph)
5. [Timeline](#5-timeline)
6. [Review queue](#6-review-queue)
7. [Projects and Projects map](#7-projects-and-projects-map)
8. [Conventions matrix](#8-conventions-matrix)
9. [Plans kanban and promises](#9-plans-kanban)
10. [Health](#10-health)
11. [Meta and internal endpoints](#11-meta-and-internal-endpoints)
12. [Endpoint index](#12-endpoint-index)
13. [Notes for the implementer](#13-notes-for-the-implementer)

---

## 1. Conventions

### 1.1 Transport and security

- The daemon listens on `127.0.0.1:7777` only (config `listen`). There is no authentication: the
  loopback interface is the trust boundary (single user, non-goals).
- **Host/Origin guard**, applied to every path (`/mcp`, `/api/v1/*`, UI):
  - `Host` must be `localhost`, `127.0.0.1`, `[::1]` or another loopback IP, with any port. Otherwise `403`.
  - If an `Origin` header is present, its host must pass the same check. Otherwise `403`.
    This defeats DNS rebinding: a page on `evil.example` that resolves to 127.0.0.1 still sends
    `Host: evil.example`.
- **No CORS.** The daemon never sends `Access-Control-Allow-*` headers. The UI is served from the same
  origin, so it needs none; a foreign page cannot read responses.
- **Writes require `Content-Type: application/json`** (otherwise `415`). Together with the missing CORS
  headers this forces a preflight for any cross-site write, which fails, so HTML forms on other sites
  cannot trigger writes (CSRF).
- Request bodies are limited to **1 MiB** (`413`). Unknown JSON fields in a body are rejected (`400`), so
  typos surface instead of being ignored.
- All responses are JSON (`application/json; charset=utf-8`) except the UI static files. API responses
  carry `Cache-Control: no-store`.
- Every path outside `/api/` and `/mcp` serves the embedded UI (`web/dist`); unknown non-API paths
  return `index.html` (client-side routing). Unknown `/api/...` paths return the JSON `404` below.

### 1.2 Types and naming

| Type | Format |
|------|--------|
| id | UUIDv7 string, lower-case, e.g. `"01a152b5-4af5-7530-bed9-26492b5f05c6"`. Sorts by creation time |
| time | RFC 3339 in UTC with seconds, e.g. `"2026-10-19T08:15:02Z"` (inputs also accept `YYYY-MM-DD`) |
| date | `YYYY-MM-DD` (plan `due`, decision `decided_at`) |
| `project` (input) | project slug **or** an absolute path, exactly as in MCP. Unknown path → global only; unknown slug → `400` with the list of known slugs |
| `project` (output) | slug string or `null` (global) |
| enums | `kind`, `status`, edge `type`, convention `category`, `enforcement`, `plan_status`, `change_type`, `note_type`: values. `GET /api/v1/meta` lists them |

- Field names are `snake_case` and **identical to the MCP tools** wherever the same thing is
  returned. REST may add fields; it never renames them.
- Query-string arrays accept both repeated keys and commas: `kinds=decision&kinds=change` ≡
  `kinds=decision,change`. Booleans are `true`/`false`.
- Absent optional output fields are omitted (as in the MCP goldens); nullable ones are `null`.
- Default visibility follows reads return only `active` nodes unless the endpoint says otherwise.
  `include_inactive=true` adds `superseded` and `archived`, never `draft`/`rejected`.
  Drafts are visible only through the review queue and by id.

### 1.3 Node object

`GET /api/v1/nodes/{id}` returns the full node (`domain.Node`, same as the MCP `lore_get` payload):

```json
{
  "id": "01a152b5-4cc1-7451-9701-8f8b676de7c5",
  "kind": "decision",
  "title": "WS-экшены assistant-gateway — контракт мобильного ассистента",
  "body": "Treat WS actions as a contract; change them together with the app.",
  "status": "active",
  "project_id": "01a152b4-de99-77ef-92ad-12d534acee7f",
  "component_id": "01a152b4-df10-7b1e-8c55-0a3f39d0c111",
  "tags": ["ws", "contract"],
  "attrs": { "context": "…", "decision": "…", "alternatives": [{ "option": "REST", "why_not": "…" }], "decided_at": "2026-10-01" },
  "confidence": 0.82,
  "evidence": "«экшены — это контракт, меняем вместе с приложением»",
  "update_of": "01a15…",
  "created_by": "agent:acme-api",
  "version": 2,
  "valid_from": "2026-10-01T09:00:00Z",
  "valid_to": null,
  "embedding_status": "done",
  "created_at": "2026-10-01T09:00:00Z",
  "updated_at": "2026-10-05T11:30:00Z"
}
```

`confidence`, `evidence` and `update_of` are omitted when empty. `attrs` is the kind-specific object of
(validated by `domain.NormalizeAttrs`; unknown attrs are rejected on write).

Compact forms used inside other responses:

```json
// peer / candidate (as in MCP lore_get edges and duplicate_candidates)
{ "id": "…", "kind": "decision", "title": "…", "status": "active" }

// edge (as in MCP); virtual belongs_to edges have no id, attrs, created_by
{ "id": "…", "type": "affects", "from_id": "…", "to_id": "…", "attrs": {}, "created_by": "agent:be", "created_at": "…" }
```

### 1.4 Errors

Every non-2xx API response has this body:

```json
{
  "error": {
    "code": "invalid_input",
    "message": "invalid input: attrs for kind convention: category \"style\" is invalid; one of: code_style, commit_style, …",
    "field": "attrs.category"
  }
}
```

- `message` is human-readable and safe to show in the UI as is (it is the same text the MCP tool error
  carries). `field` is optional — a JSON path of the offending input when known.
- `details` (optional object) carries machine data for some codes, listed below.

| HTTP | `code` | When |
|------|--------|------|
| 400 | `invalid_input` | Validation failed: bad enum, missing required field, bad UUID, unknown JSON field, `depth` out of range, unknown project slug, service kind on write |
| 403 | `forbidden_host` / `forbidden_origin` | Host/Origin guard |
| 404 | `not_found` | Node, draft or route does not exist |
| 405 | `method_not_allowed` | Known path, wrong method (`Allow` header set) |
| 409 | `conflict` | State does not allow the action: superseding a non-active node, approving a draft that is no longer `draft`, unique-constraint clash |
| 409 | `version_conflict` | `expected_version` mismatch; `details: {"current_version": 5}` |
| 413 | `payload_too_large` | Body > 1 MiB |
| 415 | `unsupported_media_type` | Write without `Content-Type: application/json` |
| 503 | `unavailable` | Database unreachable. Ollama or the extractor being down is **not** an error: search returns `degraded: true` (S6) |
| 500 | `internal` | Anything else; `message` is generic, details go to the log |

A `200` with `duplicate_candidates` from `POST /nodes` is **not** an error (it mirrors MCP).

### 1.5 Pagination

List endpoints that can grow without bound use **cursor pagination**:

- Request: `limit` (default per endpoint, max stated per endpoint) and `cursor` (opaque string from the
  previous response). Do not parse or build cursors on the client.
- Response: `{"items": [...], "next_cursor": "…" | null, "total": 123}`. `next_cursor` is `null` on the last
  page. `total` is the count matching the filters (exact; cheap at this scale).
- Order is stable within a cursor chain (sort key + `id` tie-breaker), so new rows do not duplicate items.

Endpoints with natural bounds use plain `limit` and a `truncated` flag instead: search (max 50, like MCP),
graph (max 500 nodes), timeline (max items per request).

### 1.6 Writes

All writes go through `internal/service`, the same code as MCP and CLI, so validation, dedup, supersede
and versioning rules are identical. UI writes are performed as actor **`user`** (`created_by` /
`changed_by` = `"user"`). Writes are marked **[write]** below. There is no hard delete over REST
(`lore purge` is CLI-only); "delete" in the UI is archive.

---

## 2. MCP mirror

One endpoint per MCP tool. Inputs use the MCP field names; reads take them from the query string,
writes from a JSON body. Outputs are the MCP structured content, with the REST additions noted.

### 2.1 `GET /api/v1/context` — `lore_context`

Query: `project` (required), `task?`, `paths?[]`, `max_tokens?` (default 4000).

Response `200` — `service.ContextResult`, the same object as the MCP structured content. MCP also sends the
markdown as text content; since 0.3.0 (ADR-0010) the structured content carries it too, because some clients
show the model only one of the two:

```json
{
  "project": "mobile",
  "component": null,
  "tokens": 193,
  "max_tokens": 4000,
  "truncated": false,
  "markdown": "# Lore context: mobile\nProject `mobile` (id: …) — stack: dart, flutter; default branch: master.\n\n## Conventions — must\n- [testing] Keep flutter tests green _(project; id: …)_\n…"
}
```

### 2.2 `GET /api/v1/conventions` — `lore_conventions`

Query: `project` (required), `category?`, `path?`.

Response `200` — `service.ConventionsResult`, identical to MCP:

```json
{
  "project": "be",
  "component": "src/bridge",
  "path": "app/Http/Foo.php",
  "conventions": [
    {
      "id": "…", "title": "Start every commit message with the Jira ticket key",
      "rule": "Start every commit message with the Jira ticket key",
      "category": "commit_style", "enforcement": "must", "level": "project", "key": "commit.prefix",
      "overrides": ["…global convention id…"], "rationale": "…"
    },
    {
      "id": "…", "title": "Run pint --test on changed PHP files", "rule": "Run pint --test on changed PHP files",
      "category": "code_style", "enforcement": "should", "level": "path",
      "applies_to_paths": ["*.php"], "conditional": true
    }
  ],
  "conflicts": [
    { "category": "commit_style", "key": "commit.prefix", "level": "project", "ids": ["…", "…"] }
  ]
}
```

`level` ∈ `global|project|component|path`. Order: `must` before `should`.

### 2.3 `GET /api/v1/search` — `lore_search`

Query (MCP fields): `query` (required), `project?`, `kinds?[]`, `include_inactive?` (default `false`),
`limit?` (default 10, max 50).

REST-only filters for the Search screen (filters by project, kind and status):

| Param | Type | Meaning |
|-------|------|---------|
| `statuses?[]` | `active\|superseded\|archived` | Exact status filter; overrides `include_inactive` when given |
| `project_only?` | bool, default `false` | `true` = only nodes of `project` + global ones. Default keeps MCP semantics: all projects, `project` only boosts |
| `since?` | time | Only nodes updated at or after this time |

Response `200` — `search.Result`, identical to MCP:

```json
{
  "results": [
    {
      "id": "…", "kind": "decision", "title": "WS-экшены assistant-gateway — контракт мобильного ассистента",
      "snippet": "assistant in the mobile app depends on exact WebSocket action names and JSON shapes",
      "project": "be", "status": "active", "score": 1.1243
    }
  ],
  "degraded": true
}
```

`degraded: true` means full-text only (no vector search); the UI shows the indicator. No cursor:
search is top-`limit` by design.

### 2.4 `GET /api/v1/nodes/{id}` — `lore_get`

Query: `with_edges?` (default `true`), `with_history?` (default `false`).

Response `200` — `service.NodeView`, identical to MCP:

```json
{
  "node": { "…": "full node," },
  "project": "be",
  "edges": [
    {
      "type": "belongs_to", "from_id": "<this>", "to_id": "…", "created_at": "…",
      "direction": "out", "peer": { "id": "…", "kind": "component", "title": "src/bridge", "status": "active" }
    },
    {
      "id": "…", "type": "supersedes", "from_id": "<this>", "to_id": "…", "attrs": {}, "created_by": "user",
      "created_at": "…", "direction": "out",
      "peer": { "id": "…", "kind": "decision", "title": "…", "status": "superseded" }
    }
  ],
  "history": [
    { "version": 1, "snapshot": { "…": "node at v1" }, "reason": "created", "changed_by": "user", "created_at": "…" }
  ]
}
```

Returns the node in any status (including `draft`, `rejected`). `404 not_found` for an unknown id. The node
page uses `with_history=false` and loads history through (paginated, without snapshots).

### 2.5 `GET /api/v1/nodes/{id}/neighbors` — `lore_neighbors`

Query: `edge_types?[]` (default all, including virtual `belongs_to`), `depth?` (1–3, default 1).

Response `200` — `service.Graph`, identical to MCP (`nodes`, `edges`, `truncated`; 500-node cap). The Graph
screen uses the richer `GET /api/v1/graph`; this endpoint exists for parity and scripts.

### 2.6 `POST /api/v1/nodes` — `lore_remember` **[write]**

Body — exactly the MCP input:

```json
{
  "kind": "decision",
  "title": "WS-экшены assistant-gateway — контракт мобильного ассистента",
  "body": "Treat WS actions as a contract; change them together with the app.",
  "project": "acme-api",
  "attrs": { "decided_at": "2026-10-19" },
  "links": [{ "type": "affects", "to_id": "…acme-mobile project id…" }],
  "force": false,
  "update_of": null
}
```

REST adds optional `tags?: string[]` (MCP has none; the service already supports them).

Responses:
- `201 Created` — `{"id": "…", "status": "active"}`, `Location: /api/v1/nodes/{id}`.
- `200 OK` with `update_of` — `{"id": "<update_of>", "status": "active"}` (the existing node got a new version).
- `200 OK` — duplicates found, nothing written:

```json
{ "duplicate_candidates": [{ "id": "…", "kind": "decision", "title": "…", "status": "active" }] }
```

  The UI then offers "update existing" (resend with `update_of`) or "create anyway" (`force: true`).
- `400` — `kind ∈ {commit, ticket, source, project}`, invalid attrs/links, unknown project, path outside projects.

### 2.7 `POST /api/v1/drafts` — `lore_propose` **[write]**

Body: same as plus `evidence` (required, verbatim quote).
Response `201` — `{"id": "…", "status": "draft"}`. The draft appears in the review queue. If an active
duplicate exists the draft is created with `update_of` set. The UI does not need this endpoint;
it exists for parity and scripts.

### 2.8 `PATCH /api/v1/nodes/{id}` — `lore_update` **[write]**

Body — MCP input without `id` (it is in the path), plus optional `expected_version`:

```json
{
  "patch": {
    "title": "…",
    "body": "…",
    "tags": ["ws"],
    "attrs": { "consequences": "…", "decided_at": null },
    "status": "archived"
  },
  "reason": "clarified consequences",
  "expected_version": 3
}
```

- `patch` fields are all optional but at least one must change something:
  `attrs` is merged by key (`null` deletes a key; arrays are replaced whole), `status` only
  `active ↔ archived`. Unknown patch fields → `400`.
- `reason` is required (stored in history).
- `expected_version` (REST-only, optional): if the node's current `version` differs → `409 version_conflict`
  with `details.current_version`. The UI always sends it, so an agent's concurrent edit is never overwritten
  silently.

Response `200` — MCP `UpdateOut`: `{"id": "…", "version": 4, "status": "active"}`.
`400` for superseded/rejected nodes and service kinds (commit/ticket/source/project).

### 2.9 `POST /api/v1/nodes/{id}:supersede` — `lore_supersede` **[write]**

`{id}` is MCP `old_id`. Body:

```json
{
  "new": {
    "title": "WS-экшены и JSON-схемы assistant-gateway — контракт ассистента",
    "body": "Names and payload shapes are both contract.",
    "kind": "decision",
    "project": "acme-api",
    "attrs": {},
    "links": [{ "type": "affects", "to_id": "…" }]
  },
  "reason": "payload shapes are part of the contract too",
  "expected_version": 2
}
```

`new.kind` and `new.project` default to the old node's. `expected_version` refers to
the old node (REST-only, optional).

Response `201` — MCP `SupersedeOut`: `{"new_id": "…"}`, `Location: /api/v1/nodes/{new_id}`.
`409 conflict` if the old node is not `active`.

### 2.10 `GET /api/v1/commitments` — `lore_commitments` _(P7)_

MCP input `{status?, direction?, due_before?, counterparty?, project?, limit?}`:

| Field | Values | Default |
|-------|--------|---------|
| `status` | `open`, `done`, `cancelled`, `overdue` (open and `due` < today), `all` | MCP: `open`; REST: `all` |
| `direction` | `i_owe` (the user promised), `owed_to_me` | both |
| `due_before` | `YYYY-MM-DD`, inclusive; commitments without `due` are excluded | — |
| `counterparty` | case-insensitive substring | — |
| `project` | slug or path: that project + global commitments; unknown path → global only | all |
| `limit` | 1–500 | MCP 50, REST 500 |

MCP output — `{items, total}`, active commitment nodes only (drafts stay in the inbox, archived ones are hidden):

```json
{
  "items": [
    {
      "id": "…", "title": "Send the Q3 report", "summary": "Alice — Send the Q3 report — 2026-10-16",
      "direction": "i_owe", "counterparty": "Alice", "due": "2026-10-16", "commitment_status": "open",
      "done_at": null, "origin": "manual", "overdue": true, "project": null, "project_id": null,
      "version": 1, "updated_at": "…"
    }
  ],
  "total": 1
}
```

Order: overdue first, then `due` ascending (no `due` last), then newest. `overdue` is computed at request time
with the daemon's local date, never stored. The REST response is the Promises board built from the same
list. Marking done / reopening is `PATCH /api/v1/nodes/{id}` with `{"patch": {"attrs": {"commitment_status":
"done"}}, "reason": "…", "expected_version": n}`; the service stamps `done_at` on `done` and clears it on
`open`.

### 2.11 `GET /api/v1/activity` — `lore_activity` _(ADR-0010)_

Who committed what and where, from `commit` nodes (merge commits excluded). Query = MCP input:

| Field | Values | Default |
|-------|--------|---------|
| `project` | slug or path; a path inside a component narrows to that component; unknown path → empty digest | all projects |
| `path` | file or directory, absolute or project-relative; only commits touching it (needs `project`) | — |
| `days` | 1–90 | 7 |
| `author` | case-insensitive substring of the author name | — |
| `recent` | latest commits listed per author, 1–20 | 3 |

Response — authors sorted by commit count; author names are merged case- and whitespace-insensitively; at
most 3000 commits are read (`truncated: true` beyond that):

```json
{
  "project": "be", "component": null, "path": "", "days": 7, "since": "2026-12-06", "commits": 3,
  "truncated": false,
  "authors": [
    {
      "author": "Alice", "commits": 2, "last_at": "…",
      "areas": [{"area": "src/bridge", "commits": 1}, {"area": "app/Http", "commits": 1}],
      "tickets": ["ACME-7"], "branches": ["main"],
      "recent": [{"id": "…", "hash": "3f2a…", "subject": "ACME-7 add invoice cursor", "at": "…", "branch": "main"}]
    }
  ]
}
```

`areas` is the commit's component, otherwise the top-level directory of each file (two levels under `src/`,
`services/`, `apps/`, `packages/`, `cmd/`, `internal/`, `lib/`, `app/`, `modules/`, `pkg/`). With no `project`,
every author also gets `projects` and every recent commit its `project`. Errors: `days`/`recent` out of range
and `path` without a project are `400 invalid_input`.

---

## 3. Nodes: list, history, diff, archive

The node page = `GET /nodes/{id}` + history + diff + actions
update, supersede, archive.

### 3.1 `GET /api/v1/nodes` — list

Generic filtered list for drill-downs (Health stale decisions, "all changes of project X", …).

| Param | Type | Default |
|-------|------|---------|
| `kinds?[]` | kind | all except `commit`, `source` |
| `project?` | slug or path | all projects |
| `project_only?` | bool | `false` — with `project` set, `true` excludes global nodes |
| `statuses?[]` | status (incl. `draft`, `rejected`) | `active` |
| `updated_before?`, `updated_after?` | time | — |
| `stale_days?` | int | — shorthand for `updated_before = now − N days` |
| `sort?` | `updated_at` \| `created_at` \| `title` | `updated_at` (desc; `title` asc) |
| `limit?`, `cursor?` | | 50, max 200 |

Response `200`:

```json
{
  "items": [
    {
      "id": "…", "kind": "decision", "title": "…", "status": "active",
      "project": "acme-api", "project_id": "…", "component_id": null,
      "tags": [], "version": 3, "created_at": "…", "updated_at": "…"
    }
  ],
  "next_cursor": "eyJ1IjoiMjAyNi0…",
  "total": 132
}
```

Items are **list items** (no `body`, no `attrs`); fetch the node for details.

### 3.2 `GET /api/v1/nodes/{id}/history` — version list

Query: `limit?` (default 50, max 200), `cursor?`, `with_snapshots?` (default `false`).

Response `200`, newest first:

```json
{
  "items": [
    {
      "version": 3, "reason": "clarified consequences", "changed_by": "user", "created_at": "…",
      "changed_fields": ["body", "attrs.consequences"]
    },
    {
      "version": 2, "reason": "supersedes 01a1…: payload shapes are part of the contract too",
      "changed_by": "agent:acme-api", "created_at": "…", "changed_fields": ["status", "valid_to"]
    },
    { "version": 1, "reason": "created", "changed_by": "agent:acme-api", "created_at": "…", "changed_fields": [] }
  ],
  "next_cursor": null,
  "total": 3
}
```

`changed_fields` compares each version with the previous one (top-level fields; `attrs.<key>` for attrs).
`updated_at`, `version` and `embedding_status` are never listed. With `with_snapshots=true` every item also
carries `snapshot` (the full node as in `node_versions`).

### 3.3 `GET /api/v1/nodes/{id}/diff` — diff between two versions

Query: `from?` (default `to − 1`), `to?` (default current version). `from < to`, both existing → else `400`.

Response `200`:

```json
{
  "id": "…",
  "from": 2,
  "to": 3,
  "fields": [
    { "field": "title", "before": "Old title", "after": "New title" },
    { "field": "status", "before": "active", "after": "archived" },
    { "field": "tags", "before": ["ws"], "after": ["ws", "contract"] }
  ],
  "attrs": [
    { "key": "consequences", "before": null, "after": "Mobile releases are coupled to bridge releases." },
    { "key": "decided_at", "before": "2026-10-01", "after": null }
  ],
  "body_diff": "--- v2\n+++ v3\n@@ -1,2 +1,3 @@\n Treat WS actions as a contract.\n+Change them together with the app.\n"
}
```

- `fields`: changed top-level fields among `title`, `status`, `tags`, `project_id`, `component_id`,
  `valid_to`, `confidence`. `before`/`after` keep their JSON types.
- `attrs`: changed attribute keys (deep-compared; arrays and objects shown whole).
- `body_diff`: unified diff (3 lines of context) of `body`, `""` when the body did not change. The UI renders
  it; it does not compute diffs itself.

### 3.4 `POST /api/v1/nodes/{id}:archive` **[write]**

Sugar for `PATCH` with `{"patch": {"status": "archived"}}`, because the node page has an Archive button.

Body: `{"reason": "no longer relevant", "expected_version": 3}` (`reason` required).
Response `200` — `{"id": "…", "version": 4, "status": "archived"}`. Un-archive = `PATCH` with
`status: "active"`. Archiving is the UI's only form of deletion.

---

## 4. Graph

### `GET /api/v1/graph` — ego network for the Graph screen

The graph never starts from the whole database: exactly one of `focus` or `project` is required.

| Param | Type | Default | Notes |
|-------|------|---------|-------|
| `focus` | id | — | Start node |
| `project` | slug or path | — | Start from the project node (or the component node, if the path resolves to one) |
| `depth?` | 1–2 | 1 | `3` → `400` (MCP `lore_neighbors` allows 3; the UI does not) |
| `kinds?[]` | kind | all except `commit`, `source` | Nodes of other kinds are dropped; the focus node is always kept |
| `edge_types?[]` | edge type | all (incl. virtual `belongs_to`) | |
| `statuses?[]` | `active\|superseded\|archived` | `active,superseded` | Superseded nodes are shown translucent |
| `include_global?` | bool | `false` | With `project`: also global conventions/decisions linked by edges |
| `limit?` | 1–500 | 500 | Hard cap 500 |

Traversal: breadth-first over stored edges plus virtual `belongs_to`, in both directions, filtered by
`edge_types`, then nodes filtered by `kinds`/`statuses`. _P5 note:_ the walk only passes through nodes that match
the filters (the focus node is always kept), so hidden kinds do not pull in unconnected nodes; with `project`,
`include_global=false` hides global decisions/conventions/plans/changes/notes/terms. When more than `limit` nodes qualify, keep by
(1) hop distance, (2) kind priority `project, component, decision, convention, change, plan, note, term,
ticket, commit, source`, (3) `updated_at` desc; set `truncated: true`. Edges are returned only between kept
nodes.

Response `200` — a superset of MCP `lore_neighbors`:

```json
{
  "focus": "01a152b4-de99-77ef-92ad-12d534acee7f",
  "depth": 1,
  "nodes": [
    {
      "id": "01a152b4-de99-77ef-92ad-12d534acee7f", "kind": "project", "title": "acme-api", "status": "active",
      "project_id": null, "component_id": null,
      "project": "acme-api", "hop": 0, "degree": 214, "hidden_neighbors": 180
    },
    {
      "id": "…", "kind": "decision", "title": "WS-экшены …", "status": "superseded",
      "project_id": "01a152b4-…", "component_id": "…",
      "project": "acme-api", "hop": 1, "degree": 3, "hidden_neighbors": 0
    }
  ],
  "edges": [
    { "type": "belongs_to", "from_id": "…", "to_id": "01a152b4-…", "created_at": "…" },
    { "id": "…", "type": "supersedes", "from_id": "…", "to_id": "…", "attrs": {}, "created_by": "user", "created_at": "…" }
  ],
  "truncated": false
}
```

REST additions per node: `project` (slug or `null`), `hop` (distance from focus), `degree` (all edges of the
node in the whole graph, any status), `hidden_neighbors` (neighbours not in this response — drives the
"expand" affordance). Expanding a node = a new request with `focus=<that id>&depth=1`; the client merges
results by id. Colour by `kind` and translucency for `superseded` are client concerns.

---

## 5. Timeline

### `GET /api/v1/timeline` — decisions, changes, plans and commits per project lane

| Param | Type | Default | Notes |
|-------|------|---------|-------|
| `from?` | time | `to − 90 days` | Zoom range start (inclusive) |
| `to?` | time | now | Zoom range end (exclusive). `to − from` ≤ 5 years, else `400` |
| `projects?[]` | slug | all | Lanes to include. `global` = the lane of nodes without a project |
| `kinds?[]` | `decision\|change\|plan\|commit` | all four | Other kinds → `400` |
| `include_inactive?` | bool | `false` | Adds superseded/archived decisions, changes, plans |
| `include_merges?` | bool | `false` | Merge commits |
| `commits?` | `auto\|items\|buckets\|none` | `auto` | See below |
| `limit?` | 1–5000 | 2000 | Max items (non-bucket) in the whole response |

Event time (`at`) per kind:
- `decision`: `attrs.decided_at` if set, else `valid_from`;
- `change`: `valid_from`;
- `plan`: span `at` = `created_at`, `end` = `attrs.due` (end of day UTC) or `null` if no due date;
  a plan is in range if its span intersects it;
- `commit`: `attrs.committed_at`.

Commit density: with `commits=auto`, a lane whose commits in range exceed 200 returns `commit_buckets`
instead of commit items. Bucket size is picked from the range: ≤ 14 days → hour, ≤ 180 days → day,
≤ 3 years → week, else month. `items` forces items (subject to `limit`), `buckets` forces buckets,
`none` omits commits.

Response `200`:

```json
{
  "from": "2026-07-21T00:00:00Z",
  "to": "2026-10-19T00:00:00Z",
  "bucket": "day",
  "lanes": [
    {
      "project": "acme-api",
      "project_id": "01a152b4-de99-77ef-92ad-12d534acee7f",
      "items": [
        {
          "id": "…", "kind": "decision", "title": "WS-экшены …", "status": "active",
          "at": "2026-10-01T00:00:00Z", "component": "src/assistant-gateway"
        },
        {
          "id": "…", "kind": "change", "title": "Rename ws action chat.send → chat.message", "status": "active",
          "at": "2026-10-03T12:00:00Z", "component": "src/assistant-gateway",
          "change_type": "api_contract", "breaking": true, "affects": ["acme-mobile"]
        },
        {
          "id": "…", "kind": "plan", "title": "Move push to FCM v1", "status": "active",
          "at": "2026-09-10T08:00:00Z", "end": "2026-11-30T23:59:59Z",
          "plan_status": "active", "steps_done": 2, "steps_total": 5
        },
        {
          "id": "…", "kind": "commit", "title": "ACME-306 fix ws reconnect", "status": "active",
          "at": "2026-10-04T15:02:11Z", "component": "src/assistant-gateway",
          "hash": "a1b2c3d", "ticket_keys": ["ACME-306"], "merge": false
        }
      ],
      "commit_buckets": null
    },
    {
      "project": "acme-mobile",
      "project_id": "…",
      "items": [],
      "commit_buckets": [
        { "start": "2026-10-01T00:00:00Z", "end": "2026-10-02T00:00:00Z", "count": 14 }
      ]
    },
    { "project": null, "project_id": null, "items": [], "commit_buckets": null }
  ],
  "truncated": false
}
```

- `component` is the component path or omitted. Kind-specific fields appear only on their kind.
- Lanes are ordered by slug, the global lane (`project: null`) last; lanes with no items and no buckets are
  omitted unless named in `projects`.
- `bucket` is the bucket unit used (or `null` if no lane is bucketed). `truncated: true` when `limit` cut
  items (latest items kept). Items within a lane are sorted by `at` asc.
- Zoom = a new request with a narrower `from`/`to`. Click = `GET /nodes/{id}`.

---

## 6. Review queue

Drafts come from `lore_propose` and the P4 extractors. The queue is every node with
`status = draft`.

### 6.1 `GET /api/v1/review` — inbox

| Param | Type | Default |
|-------|------|---------|
| `project?` | slug or path | all |
| `kinds?[]` | kind | all |
| `source_type?` | `file\|session\|claude_mem\|manual` | all |
| `sort?` | `created_at` \| `confidence` | `created_at` (oldest first; `confidence` = highest first) |
| `verdict?` | `approve\|reject\|merge\|rescope\|needs_human\|none` | all (reviewer suggestion filter; `none` = no open suggestion) |
| `limit?`, `cursor?` | | 50, max 200 |

Response `200`:

```json
{
  "items": [
    {
      "draft": {
        "id": "…", "kind": "convention", "title": "Start every commit message with the Jira ticket key",
        "body": "…", "status": "draft", "project": "acme-api", "project_id": "…", "component_id": null,
        "tags": [], "attrs": { "category": "commit_style", "rule": "…", "enforcement": "must", "key": "commit.prefix" },
        "confidence": 0.86,
        "evidence": "«Коммиты всегда начинаются с ACME-xxx»",
        "created_by": "ingest:session",
        "created_at": "…",
        "update_of": null
      },
      "source": {
        "id": "…", "title": "Session 3f2a… in acme-api", "uri": "file:///Users/…/transcript.jsonl",
        "source_type": "session", "created_at": "…"
      },
      "update_of": null,
      "duplicates": [
        { "id": "…", "kind": "convention", "title": "Prefix commits with ACME-xxx", "status": "active", "similarity": 0.94 }
      ],
      "links": [{ "type": "affects", "to_id": "…", "peer": { "id": "…", "kind": "project", "title": "acme-mobile", "status": "active" } }],
      "suggestion": {
        "verdict": "merge", "confidence": 0.93, "reason": "Same rule as the active convention; adds the ticket format.",
        "merge_into": "…", "merge_title": "Prefix commits with ACME-xxx", "rescope_to": null,
        "model": "opus", "prompt_version": "2026-12-11.1", "created_at": "…", "applied_at": null, "applied_by": null
      }
    }
  ],
  "next_cursor": null,
  "total": 7,
  "counts": { "decision": 3, "convention": 2, "note": 2 },
  "verdicts": { "merge": 1, "reject": 3, "none": 3 },
  "reviewer": { "model": "opus", "mode": "suggest", "auto_threshold": 0.9, "auto_actions": ["reject", "merge", "rescope"] }
}
```

- `source`: the `derived_from` target, or `null` for drafts from `lore_propose` (then `created_by` is
  `agent:<project>` and `evidence` carries the quote).
- `update_of`: when the draft proposes an update of an active node, the **current** target node in
  full so the UI can show "current vs proposed"; otherwise `null`.
- `duplicates`: active nodes of the same kind and project above the dedup threshold, most similar
  first, max 5. `similarity` is cosine (P3+) or trigram similarity of the title (until P3).
- `links`: edges the draft already has (proposed `affects`, `relates_to`, …), excluding `derived_from`.
- `counts`: drafts per kind under the current filters except `kinds` (for tab badges).
- `suggestion`: the LLM reviewer's open verdict on the draft ([docs/reviewer.md](reviewer.md), ADR-0009), or
  `null` (not judged yet, dismissed, or the reviewer is disabled). `verdict`: `approve` (optional `patch` with
  `title`/`summary`/`body`/`attrs` edits), `reject`, `merge` (`merge_into` is an active node of the same kind,
  `merge_title` its title), `rescope` (`rescope_to` is a project slug or `"global"`) or `needs_human`.
  `confidence` is 0..1. `applied_at`/`applied_by` are set once it was applied (a rescoped draft stays in the
  queue). A suggestion never changes the draft by itself.
- `verdicts`: drafts per open-suggestion verdict (`none` = without one) under the project, source and kind
  filters. `reviewer`: how the reviewer runs (`null` when `reviewer.type: noop`); the UI uses
  `auto_threshold` for "Accept confident suggestions".

### 6.2 `POST /api/v1/review/{id}:approve` **[write]** — approve or edit+approve

Body (all optional; `{}` = approve as is):

```json
{
  "patch": { "title": "…", "body": "…", "tags": [], "attrs": { "enforcement": "must" } },
  "reason": "approved in inbox"
}
```

- `patch`: the edit of "edit+approve" (hotkey `e`), same shape as `patch` minus `status`.
- Plain draft → the node becomes `active` (version +1, `reason` default `"approved"`).
- Draft with `update_of` → the patched draft content is applied to the target node as an update (version +1
  on the target, `reason` default `"approved draft <draft id>"`); the draft becomes `rejected` with
  history reason `"applied to <target id>"`, so it is not proposed again.
- Duplicates do not block approve: the human has seen them.

Response `200`:

```json
{ "id": "<node that is now active>", "status": "active", "version": 2, "draft_id": "<draft id>" }
```

`id` = `draft_id` for a plain draft, the target id for an update draft. `409 conflict` if the draft is not
`draft` any more (approved elsewhere, e.g. in `lore review` TUI); `404` if it does not exist.

### 6.3 `POST /api/v1/review/{id}:reject` **[write]**

Body: `{"reason": "not a decision, just musing"}` (`reason` optional, default `"rejected"`).
Response `200` — `{"id": "…", "status": "rejected"}`. Rejected drafts are kept so the same quote is never
proposed again (matched by the evidence hash).

### 6.4 `POST /api/v1/review/{id}:merge` **[write]** — merge into an existing node

Body:

```json
{
  "into_id": "…active node of the same kind…",
  "patch": { "body": "…merged text…" },
  "reason": "same rule, better wording"
}
```

- `into_id` (required): an `active` node of the same `kind`; otherwise `400`/`409`.
- `patch` (optional): changes applied to the target in the same transaction (version +1 on the target).
  _P5 note:_ without `patch` the draft body is appended to the target, as decided later in ADR-0004
  (#69); a target of another kind is `400`, a non-active target `409`.
- In all cases: the draft's `derived_from` edges are copied to the target (the target gains the evidence),
  and the draft becomes `rejected` with history reason `"merged into <into_id>: <reason>"`.

Response `200` — `{"id": "<into_id>", "status": "active", "version": 5, "draft_id": "…"}`.

### 6.5 `POST /api/v1/review:approve` **[write]** — bulk approve

Body: `{"ids": ["…", "…"], "reason": "bulk approve"}` (1–200 ids). Each draft is approved
without a patch, **each in its own transaction**: one failure does not roll back the others.

Response `200`:

```json
{
  "results": [
    { "draft_id": "…", "ok": true, "id": "…", "status": "active", "version": 2 },
    { "draft_id": "…", "ok": false, "error": { "code": "conflict", "message": "draft … is already active" } }
  ],
  "approved": 1,
  "failed": 1
}
```

Bulk reject is `POST /api/v1/review:reject` with the same body and response shape (`status: "rejected"`);
_P5 note:_ its counter is `rejected` instead of `approved`.

### 6.6 `POST /api/v1/drafts/{id}/suggestion/apply` **[write]** — accept the reviewer's suggestion

Body: `{}`. Applies the stored verdict through the regular review operations as the user (a human clicked
it, so `approve` is allowed here, with the suggested `patch` if any): `reject` (reason = the suggestion's
reason), `merge` into `merge_into` (6.4 without a patch), or `rescope` (the draft moves to `rescope_to` and
**stays a draft**; the history reason is `review: rescope to <slug>: …`). `needs_human` → `400`.

Response `200`:

```json
{ "draft_id": "…", "verdict": "merge", "id": "<node now holding the knowledge>", "status": "active", "version": 4 }
```

`project` is added for `rescope`. `404` when the draft has no suggestion, `409` when the node is not a draft
any more or the suggestion was already applied or dismissed.

### 6.7 `POST /api/v1/drafts/{id}/suggestion/dismiss` **[write]**

Body: `{}`. Hides the suggestion (the human disagrees); the draft stays in the queue and the reviewer does not
judge it again unless asked (`lore review suggest --draft <id>`). Response `200` —
`{"draft_id": "…", "dismissed": true}`; `404` without an open suggestion.

### 6.8 `POST /api/v1/drafts/{id}/reopen` **[write]** — undo a reject, merge or auto rescope

Body: `{"reason": "…"}` (optional). Puts a closed draft back into the queue:

- `rejected` by a reject → `draft` again (history reason `review: reopen`);
- closed by a merge (`merged into <id>`) → the merge target's title, summary, body, tags and attrs are restored
  from the version before the merge (a new version `review: undo merge of draft <id>`) and the copied
  `derived_from` edges are removed, then the draft is reopened; `409` if the target changed after the merge;
- an open draft whose last change was a rescope → moved back to its previous scope.

An applied update (`applied to <id>`) was a human approval and cannot be reopened (`409`). The draft's
suggestion is dismissed, so auto mode does not repeat the action. Response `200` —
`{"draft_id": "…", "status": "draft", "undone": "reject" | "merge" | "rescope", "project"?: "…"}`.

### 6.9 `GET /api/v1/review/auto` — auto-review history

Query: `limit?` (default 50, max 500). Suggestions applied by the reviewer itself (`reviewer.mode: auto`, actor
`reviewer:<model>`), newest first:

```json
{
  "total": 2,
  "items": [
    { "draft_id": "…", "title": "Restarted Redis today", "kind": "note", "status": "rejected", "project": "acme-api",
      "verdict": "reject", "confidence": 0.97, "reason": "One-off session chatter.", "merge_into": null,
      "rescope_to": null, "applied_at": "…", "applied_by": "reviewer:opus", "undoable": true }
  ]
}
```

`undoable` is true while 6.8 can revert the action (rejected or merged and not reopened yet; a rescoped draft
still in the queue).

---

## 7. Projects and Projects map

### 7.1 `GET /api/v1/projects` — project list (selectors, lanes, matrix rows)

Response `200` (no pagination: ~25 projects):

```json
{
  "items": [
    {
      "id": "01a152b4-de99-77ef-92ad-12d534acee7f",
      "slug": "acme-api",
      "title": "acme-api",
      "status": "active",
      "paths": ["/Users/alice/code/acme-api"],
      "stack": ["go", "php"],
      "default_branch": "staging",
      "components": [
        { "id": "…", "path": "src/assistant-gateway", "title": "src/assistant-gateway", "stack": ["go"] }
      ],
      "counts": { "decision": 12, "convention": 9, "plan": 2, "change": 30, "note": 4, "commit": 1840, "draft": 3 }
    }
  ]
}
```

`counts` are active nodes per kind belonging to the project (including its components), plus `draft` =
pending drafts. Sorted by slug.

### 7.2 `GET /api/v1/projects/map` — Projects map

| Param | Type | Default | Notes |
|-------|------|---------|-------|
| `level?` | `project\|component` | `project` | `project` rolls component endpoints up to their project |
| `since?` | time | — | Count only decisions/changes with `valid_from ≥ since` |
| `include_inactive?` | bool | `false` | Count superseded/archived decisions and changes too |

Edges between two map nodes A → B are built from:
- **`depends_on`**: stored `depends_on` edges between projects/components (direction kept: A depends on B);
- **`affects`**: every decision/change that belongs to A (via `project_id`/`component_id`) and has an
  `affects` edge to B, counted per kind.

Self-loops (A → A) are dropped. Decisions/changes without a project (global) that affect B are counted on
the node B as `affected_by_global`.

Response `200`:

```json
{
  "level": "project",
  "nodes": [
    {
      "id": "01a152b4-…", "kind": "project", "slug": "acme-api", "title": "acme-api",
      "project_id": null, "stack": ["go", "php"],
      "counts": { "decision": 12, "change": 30 },
      "affected_by_global": { "decision": 1, "change": 0 }
    },
    {
      "id": "…", "kind": "project", "slug": "acme-mobile", "title": "acme-mobile",
      "project_id": null, "stack": ["dart", "flutter"],
      "counts": { "decision": 4, "change": 6 },
      "affected_by_global": { "decision": 1, "change": 0 }
    }
  ],
  "edges": [
    {
      "from_id": "…acme-mobile…",
      "to_id": "01a152b4-…acme-api…",
      "depends_on": true,
      "affects": null
    },
    {
      "from_id": "01a152b4-…acme-api…",
      "to_id": "…acme-mobile…",
      "depends_on": false,
      "affects": {
        "decisions": 3,
        "changes": 5,
        "breaking_changes": 2,
        "last_at": "2026-10-03T12:00:00Z",
        "node_ids": ["…", "…"]
      }
    }
  ]
}
```

- One edge object per ordered pair (A, B); it can carry both `depends_on: true` and `affects`.
- `affects.node_ids`: the contributing decisions/changes, newest first, max 20 (drill-down: `GET /nodes/{id}`;
  full list: `GET /api/v1/nodes?…` is not filtered by edge, so the UI shows these 20 and the counts).
- With `level=component`, nodes include components (`kind: "component"`, `project_id` = parent, `slug` =
  `<project>/<path>`) and project nodes for items that belong to the project root.

---

## 8. Conventions matrix

### `GET /api/v1/conventions/matrix` — project × category

| Param | Type | Default |
|-------|------|---------|
| `projects?[]` | slug | all |
| `categories?[]` | category | all 12 |
| `enforcement?` | `must\|should` | both |

The matrix is resolved **at each project root** with `domain.ResolveConventions` — the same code as
`lore_conventions` — and then annotated. Rows: one `global` row (`project: null`) plus one row per project.

Item `state` (exactly one per item in a cell):

| state | Meaning | Highlight |
|-------|---------|-----------|
| `inherited` | A global rule in effect in this project | dimmed |
| `own` | Defined in this project, overrides nothing | normal |
| `overrides` | Defined in this project and overrides a global rule with the same `(category, key)`; `overrides[]` lists the ids | "overridden" marker |
| `overridden` | A global rule shadowed in this project; `overridden_by` is the project rule's id | struck through |
| `component` | Defined on a component of this project; applies only there (`component` path) | normal, grouped |
| `conditional` | Has `applies_to_paths`; applies only to matching files | normal, with globs |

Cell flags: `inherited` (any item `inherited`), `overridden` (any `overrides`/`overridden`), `conflict` (any
conflict in this cell). In the `global` row every item is `own`.

Response `200`:

```json
{
  "categories": ["code_style", "commit_style", "branching", "naming", "api_contract", "testing",
                 "security", "review", "deploy", "docs", "tooling", "other"],
  "rows": [
    {
      "project": null,
      "project_id": null,
      "cells": {
        "review": {
          "inherited": false, "overridden": false, "conflict": false,
          "items": [
            { "id": "…", "rule": "Never commit or push without explicit user approval", "enforcement": "must",
              "key": "git.approval", "level": "global", "state": "own" }
          ],
          "conflicts": []
        }
      }
    },
    {
      "project": "acme-api",
      "project_id": "01a152b4-…",
      "cells": {
        "commit_style": {
          "inherited": false, "overridden": true, "conflict": true,
          "items": [
            { "id": "…a", "rule": "Start every commit message with the Jira ticket key", "enforcement": "must",
              "key": "commit.prefix", "level": "project", "state": "overrides", "overrides": ["…g"] },
            { "id": "…b", "rule": "Prefix commits with ACME-xxx", "enforcement": "must",
              "key": "commit.prefix", "level": "project", "state": "overrides", "overrides": ["…g"] },
            { "id": "…g", "rule": "Use Conventional Commits", "enforcement": "should",
              "key": "commit.prefix", "level": "global", "state": "overridden", "overridden_by": "…a" }
          ],
          "conflicts": [
            { "category": "commit_style", "key": "commit.prefix", "level": "project", "ids": ["…a", "…b"] }
          ]
        },
        "testing": {
          "inherited": false, "overridden": false, "conflict": false,
          "items": [
            { "id": "…", "rule": "Do not write tests", "enforcement": "must", "level": "project", "state": "own" },
            { "id": "…", "rule": "Run pint --test on changed PHP files", "enforcement": "should",
              "level": "path", "applies_to_paths": ["*.php"], "state": "conditional" },
            { "id": "…", "rule": "…", "enforcement": "must", "level": "component",
              "component": "src/assistant-gateway", "state": "component" }
          ],
          "conflicts": []
        }
      }
    }
  ],
  "conflict_count": 1
}
```

- Cells with no items are omitted from `cells` (the UI renders them empty).
- Items in a cell: `must` before `should`, then by level (global → path). `overridden` items come last.
- `conflicts` uses the `domain.Conflict` shape from `lore_conventions`. Component-level conflicts appear in
  the cell of the owning project with `level: "component"`.
- Click on an item = `GET /nodes/{id}`; click on a cell = `GET /api/v1/conventions?project=<slug>&category=<c>`.

---

## 9. Plans kanban

### `GET /api/v1/plans` — plans by `plan_status`

| Param | Type | Default |
|-------|------|---------|
| `project?` | slug or path | all |
| `project_only?` | bool | `false` |
| `include_inactive?` | bool | `false` (archived/superseded plans excluded) |

Response `200` — always five columns, in this order:

```json
{
  "columns": [
    { "plan_status": "idea", "plans": [] },
    {
      "plan_status": "active",
      "plans": [
        {
          "id": "…", "title": "Move push to FCM v1", "status": "active", "version": 4,
          "project": "acme-mobile", "project_id": "…", "component": null,
          "goal": "Stop using the legacy FCM API before the shutdown",
          "due": "2026-11-30",
          "steps": [{ "text": "Service account in Vault", "done": true }, { "text": "Switch sender", "done": false }],
          "steps_done": 1, "steps_total": 2, "progress": 0.5,
          "depends_on": [{ "id": "…", "kind": "plan", "title": "…", "status": "active" }],
          "overdue": false,
          "updated_at": "…"
        }
      ]
    },
    { "plan_status": "paused", "plans": [] },
    { "plan_status": "done", "plans": [] },
    { "plan_status": "dropped", "plans": [] }
  ]
}
```

- Order within a column: `due` asc (nulls last), then `updated_at` desc. `progress` = `steps_done /
  steps_total`, `0` when there are no steps. `overdue` = `due` < today and `plan_status` ∉ {done, dropped}.
- `depends_on`: outgoing plan → plan `depends_on` edges.
- No pagination: the number of plans is small; if a column exceeds 200 plans it is cut and gets
  `"truncated": true`.

Kanban writes use `PATCH /api/v1/nodes/{id}`, no special endpoints:
- move a card: `{"patch": {"attrs": {"plan_status": "done"}}, "reason": "kanban: active → done", "expected_version": 4}`;
- tick a step: send the **whole** `steps` array (attrs merge replaces arrays) with `reason`
  `"kanban: step 2 done"`.

### 9.1 `GET /api/v1/commitments` — Promises tab _(P7)_

Query (default `status=all`). Response `200` — always five groups, in this order:

```json
{
  "groups": [
    { "group": "overdue",   "items": [ { "…": "item of", "group": "overdue" } ] },
    { "group": "this_week", "items": [] },
    { "group": "later",     "items": [] },
    { "group": "no_due",    "items": [] },
    { "group": "done",      "items": [] }
  ],
  "counterparties": ["Bob", "Alice", "HR"],
  "overdue": 3
}
```

- Groups: `done` = done or cancelled (most recently updated first); open ones by `due`: `overdue` (< today),
  `this_week` (today … today + 6), `later`, `no_due`.
- `overdue` counts overdue open commitments matching `direction`/`counterparty`/`project`, ignoring `status`
  and `limit`: the tab badge asks `?status=overdue&limit=1`.
- `counterparties`: distinct counterparties of all active commitments, most frequent first (quick-add and
  filter autocomplete).
- `400 invalid_input` for an unknown `status`/`direction`, a bad `due_before`, or `limit` out of range.

Quick add (`n` / "+ Add" in the header) uses `POST /api/v1/nodes` with kind `plan`, `commitment`,
`decision` or `note`; the write is `active` right away (manual input, no review).

---

## 10. Health

### 10.1 `GET /api/v1/health` — liveness (existing endpoint, extended)

Cheap (< 50 ms), used by `lore doctor`, the UI header badge and scripts. Response `200` when the DB is
reachable, `503` otherwise (same body shape; this endpoint does not use the error envelope so that
`lore doctor` keeps working):

```json
{
  "status": "ok",
  "db": "ok",
  "version": "0.3.0",
  "uptime_s": 5321,
  "ollama": "ok",
  "ollama_detail": "http://127.0.0.1:11434, model bge-m3:latest",
  "ollama_checked_at": "2026-12-11T05:02:10Z",
  "extractor": "down",
  "extractor_detail": "claude not found in PATH (needed for the claude_cli extractor and `lore install claude`)",
  "extractor_checked_at": "2026-12-11T05:00:40Z",
  "reviewer": "ok",
  "reviewer_detail": "claude_cli, model opus, mode suggest: 2.1.273 (Claude Code) (/usr/local/bin/claude)",
  "reviewer_checked_at": "2026-12-11T05:00:40Z"
}
```

`status`: `ok` | `degraded` (DB down). `db`: `ok` or the error text. `ollama`, `extractor` and `reviewer`:
`ok` | `down` | `disabled` | `unknown`. The endpoint never probes them itself: `lore serve` runs the same
checks as `lore doctor` in the background (Ollama every 30 s, the extractor and the reviewer every 5 min) and
the endpoint returns the last result. `unknown` only appears until the first probe finishes; `disabled` means
no Ollama URL or the `noop` extractor / reviewer. `*_detail` (the reason, never a secret) and `*_checked_at` are present once a
probe has run. Ollama down does **not** make `status` degraded (S6).

### 10.2 `GET /api/v1/health/report` — Health screen

Query: `stale_days?` (default 180), `limit?` (rows per list section, default 50, max 500).

Response `200`:

```json
{
  "generated_at": "2026-10-19T09:00:00Z",
  "services": { "db": "ok", "ollama": "down", "extractor": "ok", "version": "0.3.0", "uptime_s": 5321 },
  "counters": {
    "nodes": {
      "decision":   { "active": 41, "draft": 3, "superseded": 6, "archived": 1, "rejected": 2 },
      "convention": { "active": 37, "draft": 2 },
      "commit":     { "active": 18402 }
    },
    "edges": { "affects": 22, "depends_on": 9, "supersedes": 7, "implements": 2100, "derived_from": 160,
               "relates_to": 14, "contradicts": 1 },
    "drafts_pending": 5
  },
  "embeddings": { "pending": 12, "done": 18890, "failed": 0, "oldest_pending_at": "2026-10-19T08:40:00Z" },
  "queues": [
    { "type": "embed", "queued": 12, "running": 1, "failed": 0, "done_24h": 340,
      "oldest_queued_at": "2026-10-19T08:40:00Z", "last_error": null },
    { "type": "extract_session", "queued": 0, "running": 0, "failed": 1, "done_24h": 4,
      "oldest_queued_at": null, "last_error": "claude -p exited 1: …" }
  ],
  "extractor_budget": { "used_today": 4, "daily_limit": 30 },
  "reviewer": {
    "type": "claude_cli", "model": "opus", "mode": "suggest", "auto_threshold": 0.9,
    "used_today": 12, "daily_limit": 100, "pending": { "reject": 3, "approve": 5, "needs_human": 1 }
  },
  "sync": [
    {
      "project": "acme-api", "project_id": "…", "path": "/Users/alice/code/acme-api",
      "git": { "cursor": "a1b2c3d", "updated_at": "2026-10-19T08:50:00Z" },
      "docs": { "updated_at": "2026-10-19T08:50:02Z" },
      "stale": false
    },
    {
      "project": "acme-billing", "project_id": "…", "path": "/Users/alice/work/acme-billing",
      "git": null, "docs": { "updated_at": "2026-10-18T22:10:00Z" },
      "stale": true
    }
  ],
  "conflicts": {
    "total": 1,
    "items": [
      { "category": "commit_style", "key": "commit.prefix", "level": "project", "project": "acme-api",
        "nodes": [ { "id": "…a", "kind": "convention", "title": "…", "status": "active" },
                   { "id": "…b", "kind": "convention", "title": "…", "status": "active" } ] }
    ]
  },
  "contradictions": {
    "total": 1,
    "items": [
      { "edge_id": "…", "created_at": "…", "created_by": "ingest:session",
        "a": { "id": "…", "kind": "decision", "title": "…", "status": "active", "project": "acme-api" },
        "b": { "id": "…", "kind": "decision", "title": "…", "status": "active", "project": "acme-mobile" } }
    ]
  },
  "commitments": { "open": 9, "overdue": 3 },
  "stale_decisions": {
    "total": 4,
    "stale_days": 180,
    "items": [
      { "id": "…", "title": "…", "project": "acme-api", "updated_at": "2026-02-01T10:00:00Z", "age_days": 260 }
    ]
  }
}
```

- `counters.nodes`: per kind, per status; statuses with zero are omitted.
- `commitments` _(P7)_: active commitments with `commitment_status = open` and how many of them are overdue.
- `reviewer`: the LLM inbox reviewer: model calls today (counter `review:count:<date>`) against
  `daily_limit`, the mode and threshold, and open suggestions of open drafts by verdict; `null` when
  `reviewer.type: noop` (ADR-0009).
- Sections whose producer does not exist yet are still present: `queues: []` and `extractor_budget: null`
  before P3/P4; `embeddings` is always computed from `nodes.embedding_status`.
- `queues`: one row per `ingest_jobs.type` that has ever existed. `done_24h` counts jobs finished in the last
  24 h. `last_error`: of the most recent failed job of that type.
- `sync`: one row per project path (a project with two paths has two rows). `git` comes from `sync_state`
  (`null` before P4 or if the repo was never synced); `docs` = last `lore import docs` of that path.
  `stale` = no sync for more than 1 hour while the sync agent is installed (`git` or `docs` older than 1 h).
  _P5 note:_ `docs.updated_at` is the latest change of a `source` under the path and `stale` looks at `git` only;
  `git.cursor` is shown as the first ref tip plus the number of others.
- `conflicts`: same-level convention clashes, all projects. `contradictions`: `contradicts` edges where
  both ends are `active`. `stale_decisions`: `active` decisions with `updated_at` older than `stale_days`,
  oldest first. Each list returns at most `limit` items plus `total`; the full stale list is
  `GET /api/v1/nodes?kinds=decision&stale_days=180&sort=updated_at`.
- Each section is computed independently; if one fails (for example a slow query timing out after 2 s) it is
  returned as `{"error": {"code": "internal", "message": "…"}}` in place of the section and the rest still
  renders.

---

## 11. Meta and internal endpoints

### 11.1 `GET /api/v1/meta` — enums and limits for the UI

```json
{
  "version": "0.3.0",
  "kinds": ["project", "component", "decision", "convention", "plan", "commitment", "change", "note", "term", "ticket", "commit", "source"],
  "writable_kinds": ["component", "decision", "convention", "plan", "commitment", "change", "note", "term"],
  "statuses": ["draft", "active", "superseded", "archived", "rejected"],
  "edge_types": ["belongs_to", "supersedes", "relates_to", "depends_on", "implements", "affects", "derived_from", "contradicts"],
  "categories": ["code_style", "commit_style", "branching", "naming", "api_contract", "testing", "security", "review", "deploy", "docs", "tooling", "other"],
  "plan_statuses": ["idea", "active", "paused", "done", "dropped"],
  "directions": ["i_owe", "owed_to_me"],
  "commitment_statuses": ["open", "done", "cancelled"],
  "origins": ["manual", "session", "call", "chat"],
  "commitment_groups": ["overdue", "this_week", "later", "no_due", "done"],
  "change_types": ["api_contract", "schema", "dependency", "infra", "behavior"],
  "note_types": ["gotcha", "fact", "howto"],
  "limits": { "graph_max_nodes": 500, "graph_max_depth": 2, "search_max_limit": 50, "context_default_max_tokens": 4000 }
}
```

The values come from `internal/domain`; the UI must not hard-code them.

### 11.2 `GET /api/v1/session-context?cwd=<abs path>` — internal (SessionStart hook)

Exists since P2, used only by `lore hook session-start`. Response: `service.ContextResult`.
Not for the UI. Its error responses move to the envelope; the hook only checks the status code.

---

## 12. Endpoint index

| Method | Path | Purpose | Write | Screen |
|--------|------|---------|:-----:|--------|
| GET | `/api/v1/context` | `lore_context` | | — |
| GET | `/api/v1/conventions` | `lore_conventions` | | Conventions (cell drill-down) |
| GET | `/api/v1/search` | `lore_search` | | Search |
| GET | `/api/v1/nodes/{id}` | `lore_get` | | Node page, side panels |
| GET | `/api/v1/nodes/{id}/neighbors` | `lore_neighbors` | | — |
| POST | `/api/v1/nodes` | `lore_remember` | ✔ | Quick add (P7) |
| POST | `/api/v1/drafts` | `lore_propose` | ✔ | — |
| PATCH | `/api/v1/nodes/{id}` | `lore_update` | ✔ | Node page, Plans |
| POST | `/api/v1/nodes/{id}:supersede` | `lore_supersede` | ✔ | Node page |
| POST | `/api/v1/nodes/{id}:archive` | archive | ✔ | Node page |
| GET | `/api/v1/nodes` | filtered list | | Health drill-down |
| GET | `/api/v1/nodes/{id}/history` | versions | | Node page |
| GET | `/api/v1/nodes/{id}/diff` | version diff | | Node page |
| GET | `/api/v1/graph` | ego network | | Graph |
| GET | `/api/v1/timeline` | lanes over time | | Timeline |
| GET | `/api/v1/review` | inbox | | Inbox |
| POST | `/api/v1/review/{id}:approve` | approve / edit+approve | ✔ | Inbox (`a`, `e`) |
| POST | `/api/v1/review/{id}:reject` | reject | ✔ | Inbox (`r`) |
| POST | `/api/v1/review/{id}:merge` | merge into node | ✔ | Inbox (`m`) |
| POST | `/api/v1/review:approve` | bulk approve | ✔ | Inbox |
| POST | `/api/v1/review:reject` | bulk reject | ✔ | Inbox |
| POST | `/api/v1/drafts/{id}/suggestion/apply` | accept the reviewer's suggestion | ✔ | Inbox (`s`, "Accept confident") |
| POST | `/api/v1/drafts/{id}/suggestion/dismiss` | dismiss the suggestion | ✔ | Inbox |
| POST | `/api/v1/drafts/{id}/reopen` | undo reject / merge / auto rescope | ✔ | Inbox (auto-review Undo) |
| GET | `/api/v1/review/auto` | auto-review history | | Inbox |
| GET | `/api/v1/projects` | projects + components | | everywhere (selectors) |
| GET | `/api/v1/projects/map` | inter-project edges | | Projects map |
| GET | `/api/v1/conventions/matrix` | project × category | | Conventions |
| GET | `/api/v1/plans` | kanban | | Plans |
| GET | `/api/v1/commitments` | `lore_commitments` + promises board (P7) | | Plans → Promises, quick add |
| GET | `/api/v1/health` | liveness | | header badge |
| GET | `/api/v1/health/report` | system state | | Health |
| GET | `/api/v1/meta` | enums, limits | | everywhere |
| GET | `/api/v1/session-context` | SessionStart hook | | internal |

Performance target (P5 DoD): every GET above answers in < 300 ms on ≥ 500 nodes (plus ~20k commits), so
that each screen opens in < 1 s.

---

## 13. Notes for the implementer

Not part of the contract; hints for the P5 backend work.

- **Routing.** Go's `ServeMux` wildcards must be whole path segments, so `/nodes/{id}:supersede` cannot be a
  pattern. Register `POST /api/v1/nodes/{action}` and `POST /api/v1/review/{action}` and split
  `"<id>:<verb>"` in the handler (`review:approve` without an id is the bulk form on `/api/v1/review:approve`).
- **404 vs 400.** `service.wrapStoreErr` maps `store.ErrNotFound` to `ErrInvalid` (good for MCP). REST needs
  `404`: add a `service.ErrNotFound` (wrapping both) so transports can tell them apart; same for `409`
  (`ErrConflict` for `store.ErrNotActive`/`ErrConflict`). MCP output must not change (goldens).
- **Guard responses.** `loopbackOnly` answers `403` with plain text today; switch it to the envelope.
- **New service operations** needed: list nodes, history page + diff, graph (depth ≤ 2, filters, ranking,
  degree), timeline, review list/approve/reject/merge, projects map, conventions matrix (reuse
  `domain.ResolveConventions`; add the component-level and `overridden` annotations), plans board,
  health report. Business rules stay in `internal/service`; `internal/api` only parses and encodes.
- **`expected_version`** needs a `version = $n` predicate in the update/supersede transactions (store change →
  small separate commit).
- **Tests.** Golden JSON per endpoint like `internal/mcpserver/testdata`, plus the guard (foreign Host, foreign
  Origin, missing Content-Type) and the error envelope.
