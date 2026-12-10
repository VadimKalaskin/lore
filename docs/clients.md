# Connecting other MCP clients

`lore serve` exposes one MCP endpoint for every client: **`http://127.0.0.1:7777/mcp`**
(Streamable HTTP, no auth, loopback only). Claude Code is set up by `lore install claude`; this page covers Cursor and Codex.
These clients are best-effort: they get the MCP tools but no SessionStart hook.

Things that hold for every client:

- The daemon must be running (`lore install launchd`, or `lore serve` in a terminal). Check with
  `curl -s http://127.0.0.1:7777/api/v1/health | head -c 200`.
- Use `127.0.0.1` or `localhost` in the URL. Requests with a non-loopback `Host` or `Origin` header are
  rejected with `403` (DNS-rebinding guard), so do not reach the daemon through a LAN IP or a tunnel.
- The tools and their fields are the same as in Claude Code: `lore_context`, `lore_conventions`,
  `lore_search`, `lore_get`, `lore_neighbors`, `lore_remember`, `lore_propose`, `lore_update`,
  `lore_supersede`, plus the resource `lore://project/{slug}/conventions`.
- These clients have no SessionStart hook, so nothing is injected automatically. Paste the
  "Lore" instruction block (below) into the client's global rules so the agent calls
  `lore_context` itself.

## Cursor

Global config: `~/.cursor/mcp.json` (all projects). For one project only, put the same content in
`<repo>/.cursor/mcp.json`.

```json
{
  "mcpServers": {
    "lore": {
      "url": "http://127.0.0.1:7777/mcp"
    }
  }
}
```

Then in **Cursor Settings → MCP** the `lore` server should show a green dot and the list of tools. If it
stays red, check that the daemon is running (the health check above) and reload the window.

Instructions: **Cursor Settings → Rules → User Rules**, paste the block below.

## Codex (OpenAI Codex CLI / IDE extension)

`~/.codex/config.toml`:

```toml
[mcp_servers.lore]
url = "http://127.0.0.1:7777/mcp"
```

or the same through the CLI:

```bash
codex mcp add lore --url http://127.0.0.1:7777/mcp
```

`codex mcp list` should show `lore`; inside a session `/mcp` lists its tools. Older Codex versions
supported only stdio servers; update Codex if the `url` key is rejected.

Instructions: add the block below to `~/.codex/AGENTS.md` (global; applies to every repository).

## Instruction block

The same text `lore install claude` puts into `~/.claude/CLAUDE.md`:

```markdown
## Lore
- Before a non-trivial task, call `lore_context` (project = current working directory, task = what you are about to do).
- Before an architectural choice, check `lore_search`: the decision may already have been made.
- When the user makes a decision or sets a rule, save it with `lore_remember`
  (kind=decision|convention) including the rationale. If you are not sure it is a decision, use `lore_propose`.
- When you change a contract between projects (API, events, schemas), save `lore_remember` kind=change
  with `affects` links to the dependent projects.
- Never save secrets, tokens or personal data.
```

`project` may be a slug or an absolute path; pass the repository path the client is working in.

## Removing

Delete the `lore` entry from `~/.cursor/mcp.json` / `~/.codex/config.toml` (or `codex mcp remove lore`)
and the instruction block. Nothing else was installed for these clients.
