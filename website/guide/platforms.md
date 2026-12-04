# Platforms

| | Linux + gVisor | Linux + Firecracker | Linux without gVisor | Windows | macOS |
|---|---|---|---|---|---|
| Usable drivers | gvisor, dev | firecracker, dev | dev + warning | dev + warning | dev + warning |
| Box RAM | cgroup | cgroup in the guest (VM RAM = limit + 64 MiB) | watchdog | job object + watchdog | – |
| Box CPU / processes | cgroup | host cgroup of the VM / cgroup in the guest | – | job object | – |
| Script RSS / threads | `VmRSS − baseline` / `RLIMIT_NPROC` | `RssAnon` / `RLIMIT_NPROC` | `RssAnon` / measured | private memory / – | – |
| UID per script | ✅ | ✅, `/proc` with `hidepid=2` | – | – | – |
| Host OOM hits boxes first | all box processes `oom_score_adj` 500 | the firecracker process 500 | init and scripts 500 | – | – |
| Build | build sandbox | build microVM | host | host | host |
| Daemon started by `tsbox setup` | systemd (system daemon) | systemd | systemd | logon entry | LaunchAgent |
| API address | `/run/tsbox/tsboxd.sock` | same | same | named pipe | Unix socket |

gVisor and Firecracker exist for **amd64 and arm64** only.

## Linux

The full feature set. `sudo tsbox setup` builds the rootfs, creates the group `tsbox` and installs a systemd unit
for the system daemon; users in the group `tsbox` can use it (like the `docker` group). Needs **cgroup v2**.

## Windows

Only the `dev` driver – **no isolation**. tsboxd runs as you (no Windows service, which would run scripts as
SYSTEM), started at logon by an entry in `HKCU\…\Run`. The API is a named pipe with a DACL for your user only;
the client checks that the pipe's server process belongs to you.

Pitfalls:

- **PowerShell 5.1 strips inner quotes:** write `--params '{\"n\":1}'`, or use `--params-file`. It also drops
  empty arguments (`--name ""`).
- **Packaged apps (MSIX)** redirect `%LOCALAPPDATA%` – set `TSBOX_STATE` outside `%LOCALAPPDATA%` and `%APPDATA%`.
  `tsbox doctor` warns about it.
- **Virus scanners** can slow builds; tsbox retries renames that fail with "Access is denied".
- Deno is found via `TSBOX_DENO`, `PATH` or the npm installation (the npm wrapper is skipped).

### Isolation on Windows: use WSL2

Run tsbox inside a WSL2 distribution and use the `gvisor` driver there. For Firecracker or gVisor's kvm platform,
WSL2 needs `nestedVirtualization=true` in `.wslconfig` – which **Windows on ARM** (e.g. Snapdragon X) does not
support; gVisor with systrap works there. For hostile code, use a distribution without `/mnt/c` and without
Windows interop.

## macOS

Only the `dev` driver – **no isolation**, and no RAM, RSS or thread limits (heap, run time and watchdog still
apply). tsboxd runs as a LaunchAgent (`dev.tsbox.tsboxd`). For isolation, run tsbox in a Linux VM.

## CPU architectures

| | amd64 | arm64 |
|---|---|---|
| Prebuilt binaries (Linux, Windows, macOS) | ✅ | ✅ |
| gvisor | ✅ | ✅ |
| firecracker | ✅ (tested in CI) | ✅ (not yet tested on hardware) |
