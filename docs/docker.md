# Running lore with Docker

There are two supported layouts.

## Native binary + PostgreSQL in Docker (recommended)

The full feature set (git and Claude Code session ingestion, hooks, the `claude` extractor, launchd) needs
the binary to run natively with access to your repositories and `~/.claude`. Only the database runs in Docker:

```sh
brew install --cask vadimkalaskin/tap/lore   # or a release archive
docker compose -f deploy/docker-compose.yml up -d   # PostgreSQL 17 + pgvector on 127.0.0.1:5433
lore migrate
lore install claude                                  # MCP server + hooks + CLAUDE.md block (diff, asks y/N)
lore install launchd                                 # background daemon (Linux: lore install systemd)
ollama pull bge-m3                                   # optional: semantic search
```

## All-in-one compose

`deploy/compose.all-in-one.yml` runs the daemon, PostgreSQL/pgvector and, optionally, Ollama:

```sh
docker compose -f deploy/compose.all-in-one.yml up -d --build
docker compose -f deploy/compose.all-in-one.yml --profile embeddings up -d   # + Ollama, pulls bge-m3
curl -s http://127.0.0.1:7777/api/v1/health
```

- Schema migrations run in the one-shot `migrate` service before `lore serve` starts.
- The UI, REST API and MCP endpoint (`http://127.0.0.1:7777/mcp`) are published on the host loopback only.
  Keep it that way: the daemon has no authentication (see `docs/adr/0007-container-listen.md`).
- Logs go to stdout (`docker compose logs lore`).
- Ingestion only sees what you mount into the `lore` container; the compose file has commented read-only
  volume examples for repositories, `~/.claude` and a config file. The `claude` CLI is not in the image, so
  LLM extraction of sessions does not run in the container.
- Settings: `LORE_PORT` (host port, default 7777), `LORE_IMAGE`, `LORE_DB_PASSWORD`, `LORE_OLLAMA_URL`.
  Stop with `docker compose -f deploy/compose.all-in-one.yml down` (add `-v` to delete the data).

## Container environment

| Variable | Image default | Meaning |
| --- | --- | --- |
| `LORE_DATABASE_URL` | – | PostgreSQL URL (required) |
| `LORE_LISTEN` | `0.0.0.0:7777` | Listen address |
| `LORE_LISTEN_ALLOW_ANY` | `1` | Allow the unspecified listen address; containers only |
| `LORE_LOG_DIR` | `-` | Log directory; `-` logs to stderr |
| `LORE_OLLAMA_URL` | – | Ollama URL for embeddings |
| `LORE_CONFIG` | – | Path to a mounted config.yaml |
