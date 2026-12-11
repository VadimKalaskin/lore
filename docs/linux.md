# lore on Linux

lore runs on Linux the same way as on macOS: PostgreSQL in Docker, one native `lore` binary, and three
background jobs. On Linux the jobs are systemd **user** units instead of launchd agents. Everything below
runs as your normal user; only the Docker setup needs `sudo`.

## Prerequisites

- Docker Engine with the Compose plugin (`docker compose version`). The Docker daemon must start at boot
  so PostgreSQL comes back after a reboot, and your user must be able to run `docker` without `sudo`
  (`lore backup` and `lore restore` call `docker exec`):

  ```bash
  sudo systemctl enable --now docker
  sudo usermod -aG docker "$USER"     # then log out and back in
  ```

- systemd with a user manager (any mainstream distribution): `systemctl --user status` must work.
- Claude Code (`claude` in `PATH`) for the default extractor and reviewer, or another model provider
  ([providers.md](providers.md)), or none (`type: noop`).
- Optional: Ollama for embeddings (search falls back to full-text without it):

  ```bash
  curl -fsSL https://ollama.com/install.sh | sh
  ollama pull bge-m3
  ```

## Install

### From a release (recommended)

```bash
VERSION=$(curl -fsSL https://api.github.com/repos/VadimKalaskin/lore/releases/latest | grep -m1 '"tag_name"' | cut -d'"' -f4)
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
FILE="lore_${VERSION#v}_linux_${ARCH}.tar.gz"
cd "$(mktemp -d)"
curl -fsSLO "https://github.com/VadimKalaskin/lore/releases/download/${VERSION}/${FILE}"
curl -fsSL "https://github.com/VadimKalaskin/lore/releases/download/${VERSION}/checksums.txt" | grep " ${FILE}\$" | sha256sum -c -
mkdir -p ~/.local/bin && tar -xzf "$FILE" -C ~/.local/bin lore
export PATH="$HOME/.local/bin:$PATH"          # add to ~/.bashrc or ~/.zshrc if it is not there yet

curl -fsSLO https://raw.githubusercontent.com/VadimKalaskin/lore/main/deploy/docker-compose.yml
docker compose -f docker-compose.yml up -d    # PostgreSQL 17 + pgvector on 127.0.0.1:5433
lore migrate
lore install claude                           # MCP + hooks + ~/.claude/CLAUDE.md block (diff, asks y/N)
lore install systemd --dry-run                # show the unit files and systemctl commands
lore install systemd                          # apply after answering y
lore doctor
```

The archive contains a static binary with the web UI built in; it needs no Go or Node. To update, repeat the
download (the units keep pointing at `~/.local/bin/lore`), then `lore migrate && systemctl --user restart lore.service`.

### From source

Needs Go 1.26 and `make`; Node 22.12+ only if you want to rebuild the web UI.
In a clone of this repository (e.g. `~/code/lore`):

```bash
docker compose -f deploy/docker-compose.yml up -d   # 1. PostgreSQL 17 + pgvector on 127.0.0.1:5433
make build && bin/lore migrate                      # 2. binary (`make go` skips the UI build), then the schema
bin/lore install claude                             # 3. MCP + hooks + ~/.claude/CLAUDE.md block (diff, asks y/N)
bin/lore install systemd --dry-run                  # 4. show the unit files and systemctl commands
bin/lore install systemd                            # 5. apply after answering y
```

The units run the binary at the path `install systemd` was called with, so keep `bin/lore` in place (or copy
it to e.g. `~/.local/bin/lore` first and run `install systemd` from there). `--config <file>` is passed on as
`LORE_CONFIG`.

## The units

`lore install systemd` writes five files to `~/.config/systemd/user/` (`$XDG_CONFIG_HOME/systemd/user` if set),
runs `systemctl --user daemon-reload` and `systemctl --user enable --now lore.service lore-sync.timer
lore-backup.timer`:

| Unit | Runs | When |
|------|------|------|
| `lore.service` | `lore serve` (MCP, REST, UI, workers) | at login; restarted 15 s after it exits (`Restart=always`) |
| `lore-sync.timer` → `lore-sync.service` | `lore sync git; lore import docs` | 2 min after boot, then every 10 minutes |
| `lore-backup.timer` → `lore-backup.service` | `lore backup` | daily at 03:00 (`Persistent=true`: a missed run happens at the next boot) |

Re-running `lore install systemd` is safe: when nothing changed it prints "nothing to do"; when a unit file
changed it shows the diff, reloads systemd and restarts the affected running units.

Output goes to `${XDG_STATE_HOME:-~/.local/state}/lore/logs/` (`serve.*.log`, `sync.*.log`, `backup.*.log`;
change it with `log_dir` in the config). Useful commands:

```bash
systemctl --user status lore.service
systemctl --user list-timers 'lore-*'
systemctl --user restart lore.service             # e.g. after `make build`
bin/lore doctor                                   # checks that the units are installed and active
bin/lore uninstall systemd                        # disable, stop and remove the units (asks y/N)
```

## Starting without a login session

systemd starts user units when you log in and stops them when your last session ends. On a desktop that is
usually what you want. On a server, or to have the daemon and the 03:00 backup run while you are logged
out, enable lingering once (lore never does this for you):

```bash
loginctl enable-linger "$USER"
```

## Updating

From a release: download the new archive as in [Install](#from-a-release-recommended), then

```bash
lore migrate && systemctl --user restart lore.service
```

From source:

```bash
git pull && make build && bin/lore migrate
systemctl --user restart lore.service
bin/lore install systemd --dry-run                # only shows a diff if deploy/systemd/ changed
```

To stop the daemon before `lore restore`: `systemctl --user stop lore.service`, then
`systemctl --user start lore.service` afterwards.
