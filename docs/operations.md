# Operating lore

Everything beyond the [README](../README.md) quickstart: configuration, the CLI, ingestion, background
services, updates, backups, export and uninstalling.

- [Configuration](#configuration)
- [CLI tour](#cli-tour)
- [Automatic ingestion](#automatic-ingestion)
- [Background services](#background-services)
- [Updating](#updating)
- [Backup and restore](#backup-and-restore)
- [Markdown export (Obsidian)](#markdown-export-obsidian)
- [Uninstall](#uninstall)

## Configuration

`~/.config/lore/config.yaml` (override the path with `--config` or `$LORE_CONFIG`). Without a file the
built-in defaults below are used:

```yaml
listen: 127.0.0.1:7777
database_url: postgres://lore:lore@127.0.0.1:5433/lore?sslmode=disable
roots: [~/code]                       # where your repositories live
exclude: ["**/node_modules/**", "**/vendor/**", "**/.dart_tool/**"]
projects:                             # optional: which subfolders of a monorepo are components
  my-monorepo:
    components: [services/api, services/web]
ticket_patterns: ['\b[A-Z][A-Z0-9]+-\d+\b']
ollama: { url: http://127.0.0.1:11434, model: bge-m3 }
extractor: { type: claude_cli, min_session_turns: 6, daily_limit: 30, model: sonnet, timeout: 15m }
reviewer: { type: claude_cli, model: opus, daily_limit: 100, mode: suggest, auto_threshold: 0.9 }
secrets_denylist: ['.env*', '*sa.json', '*.pem', '*.key', 'id_rsa*']
log_dir: ~/Library/Logs/lore          # Linux: ${XDG_STATE_HOME:-~/.local/state}/lore/logs
backup: { dir: ~/lore-backups, container: lore-postgres, keep: 14 }
```

Environment overrides: `LORE_DATABASE_URL`, `LORE_LISTEN`, `LORE_LOG_DIR` (`-` = stderr), `LORE_OLLAMA_URL`.
`LORE_LISTEN_ALLOW_ANY=1` exists for containers only (see [docker.md](docker.md) and ADR-0007).

The extractor (`claude_cli`, `openai`, `anthropic`, `noop`) is described in [extractors.md](extractors.md), the
inbox reviewer (suggested verdicts for drafts, `lore review suggest|auto|eval`) in [reviewer.md](reviewer.md).

## CLI tour

`--project` takes a slug or an absolute path. A path resolves to the project and component by the longest
matching prefix, so `lore conventions --project ~/code/api/services/billing/invoice.go` gives exactly the
rules that apply to that file.

```bash
lore projects scan                      # register repositories under `roots` as project/component nodes
lore remember --kind convention --project acme-api \
  --title "Start every commit message with the ticket key" \
  --attrs '{"category":"commit_style","enforcement":"must","key":"commit.prefix"}'
lore search "how do we paginate lists" --project ~/code/acme-web
lore get <id> --history
lore update <id> --patch '{"attrs":{"enforcement":"must"}}' --reason "made strict"
lore supersede <old-id> --title "New decision" --body "..." --reason "why the old one is wrong"
lore conventions --project ~/code/acme-api/services/billing
lore context --project ~/code/acme-api --task "rename an API field"   # --detail auto|l0|l1
lore plan add "Migrate invoices to cursors" --project acme-api
lore promise add "Send the API changelog" --to "web team" --due +3d
```

Every write records a version in `node_versions`. Superseded nodes stay in history but are never returned as
current (`--include-inactive` shows them).

**Search** is hybrid: full-text (Russian + English) and bge-m3 vectors fused with Reciprocal Rank Fusion
(ADR-0002). `lore serve` embeds new and changed nodes in the background. While Ollama is down, writes keep
working, search answers full-text only with `degraded: true`, and the worker catches up later. Active nodes
are embedded before superseded and archived ones. On a slow host, `lore serve --embed-batch 2` sends smaller
batches (default 16). Background requests carry `X-Lore-Background: 1`, so a proxy in front of Ollama can
serve interactive searches first; the worker has its own Ollama client, so its failures never put search on
cooldown.

**Context bundles.** Every node has a one-line `summary` (≤ 120 chars). `lore_context` renders
must-conventions and the top 3 decisions with their key fields (L1) and everything else as one-liners with ids
(L0). Over budget, it demotes L1 → L0 before dropping items. Full nodes (L2) come from `lore_get` (ADR-0003).

```bash
lore embed                              # embed pending nodes now (--retry-failed, --all after a model change)
lore eval                               # recall@5 / MRR on eval/queries.yaml; --fts-only for degraded mode
lore eval context                       # lore_context latency p50/p95, bundle size and items
lore doctor                             # health of PostgreSQL, Ollama, extractor, daemon, hooks, services, backups
```

**Daemon and Claude Code integration:**

```bash
lore serve                              # MCP on http://127.0.0.1:7777/mcp, REST on /api/v1, UI on /
lore install claude --dry-run           # diff for ~/.claude/settings.json, ~/.claude/CLAUDE.md and the MCP command
lore install claude                     # same, then apply after answering y (backups: *.lore-backup-<time>)
echo '{"cwd":"'$PWD'"}' | lore hook session-start   # what a new session gets injected (empty if the daemon is down)
```

The SessionStart hook has a hard 1.5 s budget and prints nothing when the daemon is unavailable, so Claude
Code starts normally either way. Other MCP clients (Cursor, Codex, …): [clients.md](clients.md).

## Automatic ingestion

Everything is redacted first. LLM output only ever becomes drafts.

```bash
lore sync git [--project X]             # new commits of every repo (read-only, never fetches); first run: last 180 days
lore import docs [--no-extract]         # CLAUDE.md/AGENTS.md/docs/**/*.md as sources; changed files queue extraction
lore import claude-memory               # ~/.claude/projects/*/memory/*.md (read-only)
lore queue status                       # jobs by type/status and the review queue size
lore queue run                          # process ready jobs now (`lore serve` does this continuously)
lore queue failed                       # failed jobs with their last error
lore queue retry [id…]                  # re-queue failed jobs (all without ids) with a fresh attempt budget
lore queue purge [id…]                  # forget failed jobs (all without ids)
lore review                             # inbox: [a]pprove, [e]dit+approve in $EDITOR, [r]eject, [m]erge-into
```

The SessionEnd hook only queues the transcript (directly in PostgreSQL, or a spool file when it is down) and
exits in well under 200 ms. The daemon's worker:

- skips sessions shorter than `min_session_turns`;
- spends at most `daily_limit` extractor calls a day (sessions first, the rest waits for midnight);
- stores only `source(uri, hash)` plus drafts with a verbatim quote, never the transcript.

Rejected quotes are never proposed again. Re-running an unchanged document or transcript creates nothing.

## Background services

### macOS (launchd)

```bash
lore install launchd --dry-run     # show the three plists and launchctl commands
lore install launchd               # apply after answering y; `lore uninstall launchd` reverts
```

| Agent | Runs | When |
|-------|------|------|
| `io.github.vadimkalaskin.lore.serve` | `lore serve` (MCP, REST, UI, workers) | at login; restarted if it exits (KeepAlive) |
| `io.github.vadimkalaskin.lore.sync` | `lore sync git; lore import docs` | every 10 minutes |
| `io.github.vadimkalaskin.lore.backup` | `lore backup` | daily at 03:00 (on wake if the Mac was asleep) |

The agents run the binary at the path `install` was called with, so keep it in place. Logs go to
`~/Library/Logs/lore/`. If PostgreSQL is not up yet after a reboot, the daemon exits and launchd retries every
15 s.

### Linux (systemd user units)

`lore install systemd` installs `lore.service`, `lore-sync.timer` and `lore-backup.timer` into
`~/.config/systemd/user/`. See [linux.md](linux.md).

## Updating

```bash
lore backup                              # before an update that brings migrations
brew upgrade lore                        # or download a new release / `git pull && make build`
lore migrate                             # applies new migrations; a no-op otherwise
launchctl kickstart -k gui/$(id -u)/io.github.vadimkalaskin.lore.serve   # macOS: restart the daemon
systemctl --user restart lore.service    # Linux
lore doctor
```

The sync and backup jobs start a new process on every run, so they pick up the new binary without a restart.
If the service templates changed, re-run `lore install launchd` / `lore install systemd` (it shows a diff).

## Backup and restore

```bash
lore backup                                      # pg_dump -Fc → ~/lore-backups/lore-YYYYMMDD.dump
lore restore ~/lore-backups/lore-20260101.dump   # shows source and target, asks y/N
lore restore <file> --yes                        # no question (scripts)
```

- `pg_dump` and `pg_restore` run inside the PostgreSQL container (`docker exec lore-postgres …`), so no local
  PostgreSQL client is needed, but Docker must be running. Both commands first check that the container
  publishes 5432 on the port of `database_url`, so they never work on a different database.
- The dump goes to a temporary file, is fsynced and renamed: a failed dump never replaces a good one. Only the
  newest `backup.keep` (14) `lore-YYYYMMDD.dump` files are kept; other files in the directory are never
  deleted.
- `restore` replaces everything the dump contains in one transaction
  (`pg_restore --clean --if-exists --single-transaction`): on any error nothing changes. Before that it saves
  the current database to `lore-pre-restore-<time>.dump` (`--no-safety-dump` skips it). Stop the daemon first
  so nothing writes in between, then run `lore migrate` if the dump is older than the binary.
- Lost the Docker volume: `docker compose -f deploy/docker-compose.yml up -d` creates an empty database, then
  `lore restore` the newest dump into it.
- `lore doctor` warns when there is no dump or the newest one is older than two days.

To check a backup without touching the working database, restore it into a throwaway container on another
port:

```bash
docker run -d --rm --name lore-restore-check -p 127.0.0.1:55433:5432 \
  -e POSTGRES_USER=lore -e POSTGRES_PASSWORD=lore -e POSTGRES_DB=lore pgvector/pgvector:pg17
printf 'database_url: postgres://lore:lore@127.0.0.1:55433/lore?sslmode=disable\nbackup: { container: lore-restore-check }\n' > /tmp/lore-check.yaml
lore --config /tmp/lore-check.yaml restore --yes --no-safety-dump ~/lore-backups/lore-$(date +%Y%m%d).dump
lore --config /tmp/lore-check.yaml search "commit style"
docker stop lore-restore-check
```

## Markdown export (Obsidian)

```bash
lore export md --out ~/lore-vault                  # active nodes, commits skipped
lore export md --out ~/lore-vault --with-commits   # commits too (thousands of files)
```

There is one file per active node at `<project>/<kind>/<title>-<id8>.md` (global nodes go under `_global/`).
Each file has:

- YAML frontmatter: id, kind, status, project, summary, attrs, version and timestamps, plus `lore_export: true`;
- the node body;
- a `## Links` list of outgoing edges as `[[path|title]]` wiki-links, so Obsidian's graph and backlinks work.

The output is deterministic: a re-export rewrites only changed notes. Notes of nodes that are gone are deleted,
but only files that carry `lore_export: true`. Your own notes, `.obsidian/` and `.git/` are left alone.

## Uninstall

```bash
lore uninstall launchd            # or: lore uninstall systemd
claude mcp remove lore --scope user
```

Then remove the Claude Code hooks by hand:

- `~/.claude/settings.json`: delete the `SessionStart` and `SessionEnd` entries whose command ends in
  `lore hook session-start` / `lore hook session-end`. If nothing else changed since, restoring the
  `settings.json.lore-backup-<time>` copy does the same.
- `~/.claude/CLAUDE.md`: delete the block from `<!-- lore:begin -->` to `<!-- lore:end -->`.

The data stays in the `lore-pgdata` Docker volume and the dumps in `~/lore-backups/`.
`docker compose -f deploy/docker-compose.yml down -v` deletes the database (take a backup first).
