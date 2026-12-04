# Troubleshooting

Start with:

```bash
tsbox doctor
```

It checks `runsc`, cgroup v2, the rootfs and profiles, Deno, KVM, the daemon and which drivers are usable – and
says why one is not.

## "box has no driver" / "unknown driver"

Every box must name its driver: `--driver gvisor|firecracker|dev` or `"driver"` in `tsbox.json`. There is no
default. A box stored by tsbox 0.1 without a driver must be created again.

## The gvisor driver is not usable

| Symptom in `tsbox doctor` | Fix |
|---|---|
| `runsc` not found | install gVisor's Debian package (the direct download needs companion binaries since 20261102) |
| not root | gVisor needs the system daemon: `sudo tsbox setup` and join the group `tsbox` |
| no rootfs | `sudo tsbox setup` builds it at `/var/lib/tsbox/rootfs` (or set `TSBOX_ROOTFS`) |
| test sandbox failed with systrap | tsbox falls back to kvm by itself if `/dev/kvm` exists; force with `--platform kvm` |
| "out of memory" when starting a sandbox (WSL kernel 6.6) | use the kvm platform, or a newer WSL kernel |

## The firecracker driver is not usable

- no `/dev/kvm`: enable virtualization; in WSL2 set `nestedVirtualization=true` in `.wslconfig` (not possible on
  Windows on ARM)
- binary or kernel missing: `sudo tsbox setup --firecracker`
- "build context too large": the build VM receives the script's whole directory (limit 192 MiB) – move the
  script away from large data

## "tsboxd is not reachable"

- With `tsbox setup` on Linux: `systemctl status tsboxd`; the CLI does not start a second daemon next to a
  stopped service – it tells you how to start it.
- Permission denied on `/run/tsbox/tsboxd.sock`: add yourself to the group `tsbox` and log in again.
- Without setup the CLI starts tsboxd on demand (output in `<state>/tsboxd.log`). If that daemon ends right away
  – e.g. `runsc` missing – the CLI shows its error.
- `TSBOX_NO_AUTOSTART=1` turns autostart off; `TSBOX_HOST` points the CLI at a specific address.

## The build fails

- **Type errors abort the build** – there is no `--no-check`. Run `tsbox check script.ts --sdk …` to see them.
- **"SDK not activated"** – an import of `@tsbox/kv` etc. needs `--sdk kv`.
- **Remote / npm imports** are not allowed (`--no-remote --no-npm`). Vendor the code next to the script.
- **Imports from `../`** work only with `dev`; under gvisor/firecracker the build sees only the script's
  directory.

## A script ends immediately

A script ends when its event loop is empty. Services need `keepAlive()` or a subscription (`inbox.on`,
`cron.on`, `serve`). A `health()` handler alone does not keep it alive.

## A script is killed – exit code 137

Look at the reason: `tsbox ps -a`, `tsbox inspect <box>` or `tsbox events --box <box>`.

| Reason | Means | Try |
|---|---|---|
| `heap` | V8 heap exhausted | `--heap 128Mi` |
| `rss` | private memory above `--rss` | raise `--rss`, or `0` |
| `oom` | the whole box ran out of memory | `--mem` |
| `threads` | too many threads | `--threads` |
| `watchdog` | event loop blocked longer than `--watchdog` | avoid long synchronous work, or raise it |
| `timeout` | run time limit | `--timeout` |
| `unhealthy` | health check failed `retries` times with `--on-unhealthy restart` | fix the cause, see the reason in `inspect` |

## A script stays in `backoff` or is `broken`

It fails repeatedly; the circuit breaker opened after *n* failures in 10 minutes. Read its logs and the last exit
in `tsbox inspect`, fix the cause, then `tsbox restart <box>`.

## A box with `env:` secrets did not come back after a reboot

tsboxd keeps `env:` values in memory only. Start the box again from a shell with the variables:
`tsbox start <box>`. Or use `file:` references.

## SDK calls fail

| Code | Cause |
|---|---|
| `not_found` | SDK not activated, or no such method |
| `permission_denied` | the right is not granted, e.g. the host for `http` |
| `rate_limited` | too many calls per second – back off |
| `too_large` | parameters or result too large (http: body above `maxBody` or the 1020 KiB result) |
| `timeout` | the method's time limit |
| `unavailable` | an external provider process died; the next call restarts it |
| `internal` | a provider error – details are in the daemon's log, not in the script |

## Windows

- `--params '{"n":1}'` arrives without quotes: PowerShell 5.1 strips them – use `'{\"n\":1}'` or `--params-file`.
- Slow builds and a different state when run from a packaged app: set `TSBOX_STATE`.

## Still stuck?

Open an [issue](https://github.com/rif223/tsbox/issues) with the output of `tsbox version` and `tsbox doctor`.
Security problems: please report them [privately](/security/#reporting-a-vulnerability).
