# Running tsboxd

`tsboxd` is the daemon behind every box command – like `dockerd`. It runs boxes with every usable driver,
restores them after a restart, writes logs and serves the local API.

## Modes

| Mode | Started by | Socket / pipe | Lifetime |
|---|---|---|---|
| **System daemon** (Linux) | systemd unit from `sudo tsbox setup` (`tsbox daemon --system`) | `/run/tsbox/tsboxd.sock`, group `tsbox` | permanent |
| **User service** (Windows, macOS) | logon entry / LaunchAgent from `tsbox setup` | user socket / named pipe | permanent |
| **User daemon** | `tsbox daemon start` | user socket / named pipe | until `tsbox daemon stop` |
| **Autostarted** | the CLI, on demand, when nothing is set up | user socket / named pipe | exits after 5 min idle |
| **Foreground** | `tsbox daemon [flags]` | as configured | until Ctrl+C |

The CLI looks for a daemon in this order: `TSBOX_HOST`, on Linux the system socket, then the user daemon. If a
service is set up but not running, the CLI on Linux and macOS tells you how to start it instead of starting a
second daemon (which would hold boxes nobody looks for); on Windows it starts the same daemon the logon entry would.

An autostarted daemon of a different tsbox build is replaced automatically as long as no box is running.
Its output goes to `<state>/tsboxd.log`. `TSBOX_NO_AUTOSTART=1` turns autostart off, `TSBOX_IDLE` changes the idle
time.

## Linux: systemd

```bash
sudo tsbox setup                 # rootfs, user and group tsbox, /etc/systemd/system/tsboxd.service
sudo usermod -aG tsbox alice     # access like the docker group – then log in again
systemctl status tsboxd
journalctl -u tsboxd -f
```

The unit runs `tsbox daemon --system` **as the system user `tsbox`, not as root**, with no capabilities and
`OOMScoreAdjust=-500`. gVisor runs as `runsc --rootless`. Every Firecracker VMM runs in a jail of user
namespaces with its own UID and GID (63000 + n, subordinate IDs of tsbox, mapped with `newuidmap` from the
package `uidmap`). Boxes get cgroups below the service's own (`Delegate=yes`). Details and measurements:
[`docs/rootless-daemon.md`](https://github.com/rif223/tsbox/blob/main/docs/rootless-daemon.md).

`tsbox setup` creates the user (group `tsbox`, member of /dev/kvm's group) and its subordinate IDs. On Ubuntu
≥ 23.10 it also writes an AppArmor profile that allows tsbox and runsc to create user namespaces. It hands
`/var/lib/tsbox` to the user (the rootfs and the profiles stay root's), removes the few files only root may
read from the rootfs, and passes `TSBOX_ROOTFS` and `TSBOX_PROFILES` from its environment into the unit.
Firecracker needs `apt install uidmap`. An existing unit is only replaced with `tsbox setup --force`, which
moves an existing root installation over. Boxes created by tsbox 0.8 or older have no uploaded scripts, and tsboxd
as the user `tsbox` cannot read them in a home directory: setup names these boxes, and `tsbox start <box> …`, run by
the owner of the scripts, uploads the scripts and starts them.

Hardening on top of the user: `ProtectSystem=strict` (writable only `/var/lib/tsbox`, `/run/tsbox` and `/tmp`),
`ProtectHome=read-only`, `PrivateIPC`, `RemoveIPC`, `ProtectProc=invisible`, `DevicePolicy=closed` with only
`/dev/kvm`, `ProtectKernelModules`, `ProtectKernelLogs`, `ProtectKernelTunables`, `ProtectClock`,
`ProtectHostname`, `RestrictRealtime`, `RestrictSUIDSGID`, `LockPersonality`,
`SystemCallArchitectures=native`, a syscall deny list, `RestrictAddressFamilies` (unix, inet, inet6, netlink,
vsock) and a capability allow list. The allow list only bounds what runsc and the VMM jails may hold in their
own user namespaces. `systemd-analyze security tsboxd` rates it 4.8 (was 7.0 as root). `NoNewPrivileges` is
off because newuidmap is setuid root. The CI job `systemd` runs gVisor and Firecracker boxes under exactly
this unit and checks that no process of a box runs as root (`scripts/test-systemd-unit.sh`).

**Scripts are uploaded, not read by path.** The CLI packs the script's directory with your rights and
sends it to tsboxd (`PUT /v1/contexts/<sha256>`, skipped when tsboxd already has the same content). tsboxd
builds from that snapshot, also on restarts after a reboot, so edited files take effect with the next
`tsbox run`/`up`. The system daemon refuses specifications that it would have to read by path.

`file:` secrets are still read by tsboxd at start, with the rights of the user tsbox, so that the state
never holds secret values. Share a secret file on purpose:

```bash
setfacl -m u:tsbox:x ~ ~/secrets          # each parent directory: enter only
setfacl -m u:tsbox:r ~/secrets/api-token  # the secret: read
```

### Configuration

Daemon features are flags or environment variables. With systemd, use a drop-in:

```bash
sudo systemctl edit tsboxd
```

```ini
[Service]
Environment=TSBOX_GATEWAY=127.0.0.1:8080
Environment=TSBOX_METRICS_ADDR=127.0.0.1:9464
Environment=TSBOX_TENANT_LABEL=tenant
Environment=TSBOX_TENANT_QUOTA=boxes=10,memory=2Gi,cpu=4
```

```bash
sudo systemctl restart tsboxd
```

All flags: [CLI reference – daemon](/reference/cli#daemon).

::: warning Restarting the daemon
Boxes whose desired state is "running" and whose restart policy is not `no` are restored – rebuilt from their
sources. Boxes with `env:` secrets cannot be restored automatically; start them again with `tsbox start`.
:::

## Windows

`tsbox setup` adds `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\tsboxd`, which runs `tsbox daemon start` at
logon. tsboxd runs **as you** – not as a Windows service, which would run scripts as SYSTEM, while the only driver
on Windows (dev) does not isolate.

## macOS

`tsbox setup` installs the LaunchAgent `dev.tsbox.tsboxd`. It is restarted only after a crash, so
`tsbox daemon stop` really stops it.

## Removing

```bash
tsbox setup --remove      # stop tsboxd, remove unit / logon entry / LaunchAgent
```

Boxes, rootfs and the group stay.

## Access control

| | |
|---|---|
| User socket | directory 0700, socket 0600 – only you |
| System socket | directory 0750, socket 0660 `tsbox:tsbox` (systemd unit; `root:tsbox` when root runs it) |
| Windows pipe | DACL for your SID only; the client verifies the pipe server's owner |

Membership in the group `tsbox` is **equivalent to the user `tsbox`** (like the `docker` group): its members
start boxes with external providers that run on the host as tsbox, and the system daemon reads `file:` paths
with the rights of tsbox (scripts arrive as uploads). Under a system daemon that runs as root (an old unit, or started by
hand), the group is equivalent to root. See [Security](/security/limits).

## One daemon per state

A lock per state directory prevents two daemons on the same state. Several daemons with different `TSBOX_STATE`
directories can run side by side; their cgroups are separated by a hash of the state directory.
