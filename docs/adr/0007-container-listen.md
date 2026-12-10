# ADR-0007: Listening on all interfaces inside a container

- Status: accepted
- Date: 2026-12-10

## Context

The daemon has no authentication. Two guards keep it private:

1. `config.Validate` accepts only loopback listen addresses (`127.0.0.1`, `::1`, `localhost`).
2. `api.loopbackOnly` answers 403 to any request whose `Host` or `Origin` is not a loopback name or address
   (DNS-rebinding protection for the browser UI and MCP).

The Docker image (`Dockerfile`, `deploy/compose.all-in-one.yml`) breaks guard 1: inside a container
`127.0.0.1` is the container's own loopback, so Docker's port forwarding cannot reach a daemon bound there.
The daemon must bind `0.0.0.0` in the container.

## Decision

1. **Explicit, environment-only opt-in.** `LORE_LISTEN_ALLOW_ANY=1` (any `strconv.ParseBool` true value)
   lets `listen` be the unspecified address (`0.0.0.0:7777`, `[::]:7777`, `:7777`). It is deliberately not
   a config-file key, so a copied config cannot expose a native install; the Dockerfile sets it together
   with `LORE_LISTEN=0.0.0.0:7777`. Specific non-loopback addresses (`192.168.1.5`, a hostname) stay
   rejected even with the opt-in: the only reason for it is the container's own network namespace.
2. **The Host/Origin guard is unchanged.** The compose file and the docs publish the port on the host's
   loopback only (`127.0.0.1:7777:7777`). Clients on the host connect to `127.0.0.1:<port>` and send
   `Host: 127.0.0.1:<port>`, which passes the guard. Requests addressed to the container or bridge IP, or to
   a compose service name (`Host: lore:7777`, `Host: 172.17.0.2:7777`), get 403.
3. The container healthcheck calls `http://127.0.0.1:7777/api/v1/health` from inside the container, which
   also passes the guard.

## Consequences

- Inside the container's network the daemon socket is reachable by other containers on the same Docker
  network, but they cannot get past the Host guard without forging a loopback `Host` header. A process that
  can forge headers on the Docker network is already beyond what the guard protects against (it targets
  browsers); the compose stack puts only PostgreSQL and Ollama on that network.
- Anyone who publishes the port on all host interfaces (`-p 7777:7777`) exposes the daemon to the LAN; the
  Host guard then blocks browsers and naive clients but a deliberate client can still set `Host: 127.0.0.1`.
  The Dockerfile, compose file and docs say to bind `127.0.0.1` only. Real authentication remains out of
  scope for a single-user local tool.
- Other containers (e.g. an agent in a devcontainer) cannot use the daemon via the service name because of
  the Host guard. That is intended; they can reach it through the host's loopback port if their runtime
  allows it.
- Native installs are unaffected: without the environment variable the loopback-only rule is as before.
