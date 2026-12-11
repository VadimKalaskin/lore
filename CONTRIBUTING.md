# Contributing to lore

Thanks for your interest! lore is a personal project maintained in spare time. Issues and pull requests are
welcome, but there are no response-time guarantees.

## Before you start

- **Bugs:** open an issue with steps to reproduce, the output of `lore doctor`, your OS and the lore version
  (`lore --version`). Never paste secrets, tokens or private knowledge-base content.
- **Features:** open an issue first if the change is large or touches the MCP contract, the REST API or the
  database schema. A quick discussion saves a rewrite.
- **Security issues:** don't open a public issue. See [SECURITY.md](SECURITY.md).

There is no CLA. By submitting a pull request you agree that your contribution is licensed under the
[MIT License](LICENSE).

## Development setup

Requirements: Go (see `go.mod`), Node 22.12+ (the current LTS is recommended), Docker (integration tests start PostgreSQL via testcontainers).

```bash
make build       # npm ci + vite build of web/ (embedded UI) + go build -o bin/lore
make lint        # go vet + staticcheck
make test        # all tests; integration tests need a running Docker
make test-short  # unit tests only, no Docker needed
make sqlc        # regenerate internal/store/dbq from internal/store/queries/*.sql
cd web && LORE_URL=http://127.0.0.1:7777 npm run dev   # UI with hot reload, API proxied to the daemon
```

If your Go toolchain fails to link on macOS (an SDK/Command Line Tools mismatch), build with `CGO_ENABLED=0`:
lore does not need cgo.

## Code layout

| Path | What lives there |
|---|---|
| `cmd/lore` | CLI (cobra): thin commands over the service layer |
| `internal/domain` | Node kinds, attrs validation, edge rules, convention resolution |
| `internal/service` | Business rules: remember, propose, supersede, context bundles, review |
| `internal/store` | PostgreSQL access; all SQL in `internal/store/queries/*.sql`, compiled by sqlc |
| `internal/mcpserver` | MCP tools over the service |
| `internal/api` | REST API for the web UI (contract: [docs/api.md](docs/api.md)) |
| `internal/search`, `internal/embed` | Hybrid search (full-text + vectors, RRF) and embeddings |
| `internal/ingest`, `internal/extract`, `internal/redact` | Git/docs/session ingestion, LLM extraction, secret redaction |
| `web/` | Vite + React + TypeScript UI, embedded into the binary |
| `docs/adr/` | Architecture decision records |

## Rules of the road

- **Tests are required** for behaviour changes. Areas that must stay covered: convention resolution,
  supersede, dedup, redaction, import idempotency and the MCP contract.
- **Business rules go to `internal/service`**, not to the store, the CLI or SQL.
- **The MCP contract and REST field names are stable.** Removing or renaming a tool, a parameter or a field
  needs an ADR in `docs/adr/` and a CHANGELOG entry. Additive changes are fine.
- **LLM output never becomes active knowledge directly**: extracted items are drafts with a verbatim quote and
  go through review.
- **Never store secrets.** Anything that reads files or transcripts must go through `internal/redact` and the
  denylist.
- Code comments and docs are in English. Run `gofmt` (or `make fmt`) before committing.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/):
  `feat(search): …`, `fix(mcp): …`, `docs: …`. The changelog is generated from them.

## Pull requests

1. Fork, create a branch from `main`.
2. Keep the PR focused: one feature or fix.
3. Make sure `make lint` and `make test` pass. CI runs the same checks plus gitleaks.
4. Describe what changed and why; link the issue.
