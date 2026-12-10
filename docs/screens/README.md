# Web UI screenshots

Taken against a throwaway database filled with `lore demo seed` (the fictional company Acme), 1440×900 at 2×.

| Screen | File |
|--------|------|
| Graph: ego network of `acme-api`, depth 2, global nodes included | [graph.png](graph.png) |
| Inbox: drafts from agents with the verbatim evidence, keyboard review (j/k, a, e, r, m) | [inbox.png](inbox.png) |
| Conventions matrix: global → project → component, inherited and overridden rules | [conventions.png](conventions.png) |
| Search: hybrid full-text + vector search | [search.png](search.png) |
| Plans: kanban with steps, due dates and dependencies; promises on the second tab | [plans.png](plans.png) |

Every screen is designed to render its data within 1 s of navigation. Graphs above 250 nodes switch from the
force layout to a concentric layout by hop, so the 500-node cap renders without freezing the page.

To retake them: start a temporary PostgreSQL on a spare port, point a config file at it, then run
`lore --config <file> migrate`, `lore --config <file> demo seed` and `lore --config <file> serve` with
`listen: 127.0.0.1:17777`.
