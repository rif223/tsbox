# Boxhand-Agent

**boxhand-agent** gives a [Boxhand](./boxhand) on another machine access to a tsbox daemon – similar to the
Portainer agent. Run it next to `tsboxd` on a Linux server (for example one with the Firecracker driver), and manage
that server's boxes, logs, statistics, events and projects from your local Boxhand as if they were local.

[GitHub: rif223/boxhand-agent](https://github.com/rif223/boxhand-agent) · current version 0.4.0 · needs tsbox 0.10.1 · MIT license

```
this PC                                   other machine
┌───────────┐   HTTPS, pinned cert   ┌────────────────┐   unix socket   ┌────────┐
│  Boxhand  │ ─────────────────────▶ │ boxhand-agent  │ ──────────────▶ │ tsboxd │
└───────────┘   Bearer token         └────────────────┘                 └────────┘
```

## What it is – and is not

- **No UI, no accounts.** One API token, nothing else. Accounts, API tokens, settings, schedules and notifications
  stay with the Boxhand that connects.
- **Only what a remote environment needs:** boxes (including health checks), network (gateway, routes, allowed
  hosts), logs, stats, events, projects (files, history, up/down, check), storage, SDKs, starting a single script,
  and starting/stopping the daemon. Every other route answers 404.
- **No incoming HTTP for boxes.** The agent only talks to the tsboxd API socket. [Exposed boxes](/guide/http-gateway)
  are reached through the gateway of tsboxd, never through the agent – and the agent never turns the gateway on.
- **Its own TLS certificate.** Self-signed and created on first use. Boxhand stores its SHA-256 fingerprint and only
  talks to exactly this certificate – no CA needed.
- **Token stored as a hash.** `boxhand-agent init` shows the token once; the agent keeps only its SHA-256.
- **Projects live on the agent's machine.** The agent reads their files and uploads them to tsboxd
  ([build contexts](/reference/http-api)), so they only have to be readable for the agent's user. `file:` secrets
  are read by tsboxd itself and have to be readable for the user `tsbox` (`setfacl -m u:tsbox:r <file>`).

## Requirements

- Linux with a running **tsboxd 0.7 or newer**, 0.10 recommended (`sudo tsbox setup`, optionally `--firecracker`)
- the **`tsbox` CLI in the daemon's version** next to the agent: a system daemon of tsbox 0.9 refuses an older CLI,
  and starting a script with a chosen [runtime](/guide/runtimes) needs 0.10
- Go 1.26 to build

With an older daemon most things work, but health checks (before 0.5) and the network view (before 0.7) answer 404.

## Install

```bash
git clone https://github.com/rif223/boxhand-agent && cd boxhand-agent
make build-linux                                   # bin/boxhand-agent-linux-amd64 (and -arm64)
sudo ./scripts/install.sh bin/boxhand-agent-linux-amd64 <user>
```

The install script copies the binary to `/usr/local/bin`, installs the systemd unit `boxhand-agent.service` for
`<user>` and enables it. `<user>` needs the group **`tsbox`** to reach the daemon socket. The service keeps
retrying until a token exists.

Then, as `<user>`:

```bash
boxhand-agent init --data ~/.config/boxhand-agent
```

It prints the **token** (only this once) and the **certificate fingerprint**. Within 10 seconds the service starts
serving on port **9001**.

The installed unit:

```ini
[Unit]
Description=Boxhand-Agent (remote access to tsboxd)
After=tsboxd.service
Wants=tsboxd.service

[Service]
User=<user>
Group=<user>
SupplementaryGroups=tsbox
ExecStart=/usr/local/bin/boxhand-agent --listen 0.0.0.0:9001 --host unix:///run/tsbox/tsboxd.sock --data /home/<user>/.config/boxhand-agent
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
```

## Add it in Boxhand

**Settings → Environments → Add environment → Boxhand-Agent:**

| Field | Value |
|---|---|
| Address | `https://<agent machine>:9001` |
| Certificate fingerprint | from `boxhand-agent init` or `boxhand-agent fingerprint` |
| Agent token | from `boxhand-agent init` |
| Environment there | `local` |

Only **administrators** of that Boxhand can use the environment, because the agent token has full rights over the
daemon.

## Commands and flags

```
boxhand-agent init          create the certificate and a new token (prints the token once)
boxhand-agent fingerprint   print the certificate fingerprint
boxhand-agent [flags]       serve
```

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--listen` | `BOXHAND_AGENT_LISTEN` | `:9001` | address – always TLS |
| `--host` | `TSBOX_HOST` | `unix:///run/tsbox/tsboxd.sock` | tsboxd address |
| `--tsbox` | `BOXHAND_TSBOX` | `tsbox` | path to the tsbox CLI |
| `--data` | `BOXHAND_AGENT_DATA` | `~/.config/boxhand-agent` | data directory |

The data directory holds `agent.crt`, `agent.key` (mode 0600), `agent.json` (token hash), the project list, the
project history and an activity log of all changing requests (`activity.jsonl`).

## Network and security

- Open port 9001 **only for the machine that runs Boxhand** (firewall).
- A new token (`boxhand-agent init` again) replaces the old one; restart the service and update the environment in
  Boxhand.
- The agent token is equivalent to membership in the group `tsbox` – i.e. the rights of the user `tsbox` on that
  machine (root under a system daemon that runs as root). Treat it like an SSH key.

### Windows with WSL2

The agent can run inside WSL2 – for example Ubuntu with nested virtualization for Firecracker:

1. Set `networkingMode=mirrored` in `%USERPROFILE%\.wslconfig`, so WSL is reachable on the host's LAN address.
2. Allow port 9001 inbound for WSL (elevated PowerShell):

   ```powershell
   New-NetFirewallHyperVRule -Name boxhand-agent -DisplayName 'Boxhand-Agent' -Direction Inbound `
     -VMCreatorId '{40E0AC32-46A5-438A-A0B2-2B479E8F2E90}' -Protocol TCP -LocalPorts 9001 `
     -RemoteAddresses <IP of the Boxhand machine> -Action Allow
   ```

3. WSL stops a distribution shortly after its last session ends – and with it `tsboxd`, the agent and all boxes.
   A scheduled task at logon that runs
   `conhost.exe --headless wsl.exe -d Ubuntu-24.04 --exec sleep infinity` keeps it running.

## How it works

The agent speaks the same HTTP API as Boxhand for a single environment (`local`), so Boxhand forwards requests to
it unchanged. All routes are listed in `internal/api/routes.go`.

| Package | Purpose |
|---|---|
| `cmd/boxhand-agent` | commands `init`, `fingerprint` and the server |
| `internal/agent` | certificate and token |
| `internal/api` | HTTP API: token check, routes, handlers, activity log |
| `internal/envs` | the one environment `local` |
| `internal/projects` | project list and file history |
| `internal/activity`, `internal/cli`, `internal/daemon` | activity log, tsbox CLI, daemon connection |
