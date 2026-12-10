# Web UI screenshots (P5)

Taken on 2026-10-19 with the built-in browser of the Claude desktop app against a second daemon
(`lore serve --no-workers` on `127.0.0.1:7778`) that shares the real database with the
launchd daemon: ≈ 4000 nodes (3470 commits, 275 sources, 26 projects, 20 conventions, 6 decisions) and
100+ drafts.

The real database has no plans, changes or edit history yet, so the screens that need them were also taken on a
throwaway demo database (separate Postgres container, seeded through the REST API): files named `*-demo.png`.
The UI never wrote to the real database during testing.

| Screen | Real data | Demo data |
|--------|-----------|-----------|
| Inbox (keyboard: j/k, a, e, r, m, x, Shift+A) | [inbox.png](inbox.png), [inbox-dark.png](inbox-dark.png) | |
| Search (filters; degraded indicator) | [search.png](search.png) | [search-degraded-demo.png](search-degraded-demo.png) |
| Graph (ego network of a project, depth 2, side panel, expand) | [graph.png](graph.png), [graph-dark.png](graph-dark.png) | |
| Projects map | [projects-map.png](projects-map.png) | [projects-map-demo.png](projects-map-demo.png) |
| Timeline (lanes, commit buckets, zoom) | [timeline.png](timeline.png) | [timeline-demo.png](timeline-demo.png) |
| Conventions matrix (inherited, overridden, conflict) | [conventions.png](conventions.png) | [conventions-demo.png](conventions-demo.png) |
| Plans (kanban, steps, overdue) | (empty board) | [plans-demo.png](plans-demo.png) |
| Health | [health.png](health.png) | |
| Node page (markdown, attributes, edges, history; diff v1 → v2) | [node.png](node.png) | [node-history-diff-demo.png](node-history-diff-demo.png) |

## P7: promises and quick add

Taken on 2026-10-19 against `lore serve --no-workers` on `127.0.0.1:7779` over a throwaway database
(container on :5435, migration 00004 applied, projects from `lore projects scan`, promises and plans added with
`lore promise add` / `lore plan add` and through the UI). The real database was not touched: it has no
migration 00004 yet.

| Screen | File |
|--------|------|
| Plans → Promises: groups, direction/counterparty filters, `x` marks done | [promises-demo.png](promises-demo.png), [promises-dark-demo.png](promises-dark-demo.png) (dark, "I promised") |
| Quick add (`n` or "+ Add"): type, what, to whom with autocomplete, due, project | [quick-add-demo.png](quick-add-demo.png) |
| Plans tab with the Promises badge and "+ Plan" | [plans-tabs-demo.png](plans-tabs-demo.png) |
| Inbox: a commitment draft (origin=session) | [inbox-commitment-demo.png](inbox-commitment-demo.png) |
| Health: overdue / open promises | [health-promises-demo.png](health-promises-demo.png) |

API timings on that database: `GET /commitments` 41 ms, `?status=overdue&limit=1` 10 ms, `/health/report` 23 ms.

## Load times (DoD: < 1 s per screen)

Measured in the browser on the real database: time from navigation until the screen rendered its data (no
spinner), and the API calls it made.

| Screen | Ready | API calls (ms) |
|--------|------:|----------------|
| Inbox | 239 ms | review 96–137 |
| Search `WS actions` (hybrid, Ollama up) | 291 ms | search 220 |
| Graph `acme-api`, depth 2 | 103 ms | graph 17 |
| Graph `acme-api` with commits (500-node cap, truncated) | < 1 s, no freeze | graph 127 |
| Projects map | 84 ms | projects/map 8 |
| Timeline, 90 days / 1 year | 140 / 128 ms | timeline 36 / 30 |
| Conventions | 88 ms | conventions/matrix 6 |
| Plans | 91 ms | plans 9 |
| Health | 104 ms | health/report 26 |
| Node page | 103 ms | node 11, history 13 |

Graphs above 250 nodes use a concentric layout by hop instead of the force layout, so the 500-node cap renders
without freezing the page.
