# Boxhand

**Boxhand** is a web UI for tsbox, inspired by Dockhand: a single Go binary with a built-in web frontend (React,
Mantine, Vite) that talks to the tsbox daemon. Run scripts, manage projects, follow logs, watch CPU and RAM,
schedule jobs and get notified when something breaks – from the browser.

[GitHub: rif223/boxhand](https://github.com/rif223/boxhand) · current version 0.4.0 · needs tsbox 0.10.1

```bash
boxhand            # → http://127.0.0.1:7878
```

## Features

| Page | What you get |
|---|---|
| **Dashboard** | key figures, environments with CPU/RAM, what needs attention (crashed, unhealthy, degraded), storage, recent activity, upcoming schedules, tag filter |
| **Logs** | pick several boxes on the left, one shared live console on the right |
| **Projects** | projects with their boxes as a table or cards: state filter, driver, health, uptime, restarts, live CPU/RAM, multiple selection, log bar |
| **Box window** | overview with health per script and "Check now", logs, outgoing websites (`http`) and incoming HTTP (gateway path `/<box>/`), limits, runtime and health checks, events, inspect, send inbox messages; open and edit the box's files |
| **Project window** | files with a code editor, file history, `up` / `down` |
| **Run script** | start a single file as a box – with driver, runtime, limits, SDKs, health checks, gateway exposure and optional cron schedule |
| **Network** | the gateway of tsboxd, the exposed boxes with their endpoints and URLs (copy), and the hosts each box may reach |
| **Schedules** | start, stop or restart boxes and run `up` / `down` of projects on a cron schedule |
| **Activity** | daemon events (crashes, OOM, watchdog, …) and Boxhand actions – who triggered what |
| **Storage** | kv data of the scripts, read-only |
| **SDKs** | bundled and installed SDKs |
| **Settings** | general, environments, notifications, users, API tokens, security, about (`tsbox doctor`) |

Search with `Ctrl+K`; light/dark at the bottom left; English and German in the settings.

### Every box its own folder

Like a service in Docker Compose, every box has its own folder – the common directory of its entry files, e.g.
`web/` with `main.ts` and `lib/…`. "Open files" in the box window shows that folder as a file tree with an editor:
view, edit and create the files the script imports, then update the box to rebuild it. Updating, starting and
restarting a box uploads its folder again first ([build contexts](/reference/http-api)), so the box is built from the
edited files. Files of project boxes go
through the project (with history).

### Notifications

Crashes, OOM, unhealthy scripts, open circuit breakers, quarantined boxes, violations and failed schedules can be
sent to **ntfy**, **Discord**, **Slack**, **Gotify** or a generic **webhook**. The same message is sent at most
once per minute.

## Install

Boxhand needs Go 1.26+ and Node 22.12+ to build:

```bash
git clone https://github.com/rif223/boxhand && cd boxhand
make build                     # builds web/ and embeds it → bin/boxhand
./bin/boxhand
```

`make release` cross-compiles static binaries for Linux (amd64, arm64), macOS (arm64) and Windows (amd64).

Boxhand needs the `tsbox` CLI in `PATH` (or `--tsbox`) for `up` / `down`, `doctor` and starting daemons – in the
same version as the daemon: a system daemon of tsbox 0.9 refuses an older CLI, which
sends scripts by path, and choosing a runtime needs a CLI 0.10.

## Configuration

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--listen` | `BOXHAND_LISTEN` | `127.0.0.1:7878` | address of the web server |
| `--host` | `TSBOX_HOST` | like the tsbox CLI | tsboxd address of the default environment (`unix://…`, `npipe://…`) – first start only |
| `--tsbox` | `BOXHAND_TSBOX` | `tsbox` | path to the tsbox CLI |
| `--data` | `BOXHAND_DATA` | user config dir `/boxhand` | data directory (accounts, environments, projects, settings) |
| `--tls-cert`, `--tls-key` | `BOXHAND_TLS_CERT`, `BOXHAND_TLS_KEY` | | HTTPS – required on network addresses |
| `--insecure-http` | | | allow plain HTTP on a network address – only behind a TLS reverse proxy |
| | `BOXHAND_PASSWORD` | | one-time takeover: becomes the account `admin` on the first start |
| `--version` | | | print the version |

## Accounts

- On first opening you create the **first admin account**; until then Boxhand stays locked. On a network address
  this also needs the **one-time code** from the start log.
- Roles: **admin** and **read-only**.
- API tokens for scripts and other Boxhands: Settings → API tokens (only a hash is stored).
- Lost password:

  ```bash
  boxhand user reset-password <name>
  ```

  prints a new password and ends all sessions of that user.

## Environments

An **environment** is a tsbox daemon Boxhand talks to. Add several under **Settings → Environments** and switch at
the top of the sidebar. Every project belongs to one environment; `up` / `down` run there.

| Kind | Meaning |
|---|---|
| **Automatic** | like the tsbox CLI: `TSBOX_HOST`, the system socket (Linux), the user daemon |
| **Existing daemon** | a fixed address, e.g. `unix:///run/tsbox/tsboxd.sock` |
| **Managed by Boxhand** | Boxhand starts its own user daemon with its own state directory, optionally without idle shutdown |
| **Remote** | another Boxhand or a [Boxhand-Agent](./boxhand-agent) on the network – over HTTPS with an API token and a pinned certificate fingerprint |

Every box picks its own [driver](/guide/drivers), so one Linux environment can run `gvisor`, `firecracker` and
`dev` boxes side by side. The system daemon refuses `dev`; Boxhand offers only the drivers a daemon reports as
available.

If the daemon allows more than one [JavaScript runtime](/guide/runtimes) (`tsbox daemon --allow-runtime`, tsbox
0.10+), "Run script" and the limits of a project's box offer the choice; without one the box gets the daemon's
default. The box window shows the runtime of a box, **Settings → Environments** the runtimes of each daemon.

## Platforms

| | |
|---|---|
| Linux | system daemon via `/run/tsbox/tsboxd.sock` (Boxhand's user needs the group `tsbox`), or a user daemon |
| macOS, Windows | user daemon, driver `dev` without isolation – Boxhand shows a warning |

To manage an isolated Linux daemon from a Windows or macOS desktop, run a [Boxhand-Agent](./boxhand-agent) there.

## Security

Access to the tsbox socket equals the rights of the user `tsbox` (root under a system daemon that runs as root),
like the `docker` group, and Boxhand holds it. Therefore:

- Boxhand **listens only on `127.0.0.1`** by default.
- On loopback it **checks the `Host` header** (against DNS rebinding).
- Changing API calls require the header **`X-Boxhand: 1`** (against CSRF).
- On a network address, **HTTPS is required** – directly (`--tls-cert`, `--tls-key`) or behind a TLS reverse proxy
  (`--insecure-http`).
- The first account over the network needs the one-time code from the log.

Give read-only users the read-only role; only admins can use remote environments.

## Examples

The repository ships projects and scripts to try:

| Example | Content |
|---|---|
| `examples/demo` | one box with a ticker script (kv + log) and a script that crashes on purpose |
| `examples/shop` | three boxes (`orders`, `mailer`, `reports`); `reports` runs two scripts |
| `examples/monitoring` | `heartbeat`, `checks` (two scripts, warnings and errors) and `migrate`, a one-off job |
| `examples/single` | single scripts for "Run script": `hello.ts`, `counter.ts` (kv), `clock.ts` (runs forever), `crashy.ts` (crashes – start with `on-failure:3`) |

The example projects use the `dev` driver so they run everywhere; on Linux set `gvisor` or `firecracker` – the
system daemon refuses `dev`.

## Development

```bash
go run ./cmd/boxhand --dev     # API only, on :7878
cd web && npm run dev          # Vite on :5173, forwards /api to :7878
```
