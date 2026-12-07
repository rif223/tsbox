# Drivers and isolation

A **driver** is the isolation technology behind a box. Every box names its driver – there is **no default**,
so a box can never silently fall back to running without isolation.

```bash
tsbox run bot.ts --driver gvisor
```

```jsonc
// tsbox.json
"boxes": { "bot": { "driver": "gvisor", … } }
```

## Comparison

| | `gvisor` | `firecracker` | `dev` |
|---|---|---|---|
| Platforms | Linux amd64/arm64 | Linux amd64/arm64 with KVM | Linux, Windows, macOS |
| Boundary | gVisor user-space kernel (sentry) + seccomp | one microVM per box (hardware virtualization) | **none** – only Deno permissions |
| Network | none (`--network=none`) | no network device | Deno without `--allow-net` |
| Filesystem | read-only rootfs, no overlay, empty read-only `/tmp` | read-only rootfs image, empty read-only `/tmp` | host filesystem (Deno permissions) |
| UID per script | ✅ | ✅ + `/proc` with `hidepid=2` | – |
| Build | in a build sandbox | in a build microVM | on the host |
| Start of a box (measured) | ≈ 1.2–1.4 s | ≈ 1.0 s | ≈ 6–60 ms |
| Use for | **untrusted code** | untrusted code, strongest separation between boxes | development, your own trusted code |

See [Benchmarks](/internals/benchmarks) for detailed numbers.

## gvisor

The default choice for untrusted code on Linux. Each box is one [gVisor](https://gvisor.dev) sandbox:

- `runsc --network=none --host-uds=none --overlay2=none`, read-only rootfs, empty read-only `/tmp`
- `tsbox-init` runs as PID 1 of the sandbox with only `SETUID`, `SETGID` and `KILL`
- each script: own UID, no capabilities, `no_new_privs`, `RLIMIT_NPROC`, empty environment
- box limits as a cgroup (`memory` without swap, `cpu`, `pids`); the kernel's OOM killer hits the largest script

**Requirements:** root (the system daemon from `sudo tsbox setup`), `runsc` in `PATH`, cgroup v2 and a rootfs with
`/usr/local/bin/deno` at `TSBOX_ROOTFS` or `/var/lib/tsbox/rootfs`. `tsbox setup` builds the rootfs.

gVisor counts as usable only after a test sandbox started. It uses the `systrap` platform and switches to `kvm` by
itself where systrap does not work; force one with `tsbox daemon --platform kvm` or `TSBOX_PLATFORM`.

::: tip Installing gVisor
Since release 20261102, `runsc` needs companion binaries next to it, and the direct download URL returns 404.
Install the [Debian package](https://gvisor.dev/docs/user_guide/install/) instead.
:::

## firecracker

Opt-in, for the strongest separation between boxes: every box runs in its own
[Firecracker](https://firecracker-microvm.github.io/) microVM, with tsbox itself as PID 1 in the guest.

- no network device; host and guest talk only over vsock
- read-only rootfs image (built from the profile's rootfs plus the tsbox binary, content-addressed)
- `/proc` with `hidepid=2`, minimal `/dev`, hardening sysctls (no user namespaces, no unprivileged BPF)
- box limits as a cgroup inside the guest; the host cgroup of the VM enforces CPU; VM RAM = box memory + 64 MiB
- [jailer](/operations/firecracker#jailer) when it is installed (`TSBOX_FC_JAILER=0` turns it off): chroot and
  an own UID per VMM

**Requirements:** root, `/dev/kvm`, the `firecracker` binary, a guest kernel (`TSBOX_FC_KERNEL`, default
`/var/lib/tsbox/firecracker/vmlinux`), `e2fsprogs` and the same rootfs as gVisor.
`sudo tsbox setup --firecracker` installs binary, jailer and kernel. See [Firecracker](/operations/firecracker).

## dev

Runs Deno directly on the host. **It does not isolate.** It still enforces Deno's permissions (none), the frame
protocol, SDK grants, artifact integrity and – depending on the platform – some limits:

| Limit | Windows | Linux | macOS |
|---|---|---|---|
| Box RAM | job object + watchdog | watchdog | – |
| Box CPU / processes | job object | – | – |
| Script RSS | private memory | `RssAnon` | – |
| Script threads | – | measured | – |
| Heap, run time, watchdog | ✅ | ✅ | ✅ |

tsbox prints the warning **"NO isolation"** for every dev box (even with `-q`).

::: danger Refuse the dev driver
On machines that run untrusted code, set `TSBOX_REQUIRE_ISOLATION=1` (or `tsbox.WithRequireIsolation()` in Go).
tsbox then refuses every box with the dev driver. The system daemon does this by default; only
`tsbox daemon --system --allow-dev-driver` allows it again.
:::

## One daemon, all drivers

A single tsboxd runs boxes with **every** driver usable on the machine. Drivers are loaded when the first box
needs them; a failed load is retried after 30 seconds, so a driver set up later works without restarting the
daemon. A driver that cannot be loaded fails only the boxes that ask for it.

```bash
tsbox doctor
```

shows which drivers the daemon can use – and why one is missing: no root, no KVM, WSL2 on Windows on ARM, an
unsupported CPU architecture, a failed test sandbox, …

A box keeps the driver it was created with. A box stored by tsbox 0.1 without a driver does not start until it
is created again.

## Choosing

```
Is the code yours and trusted? ──yes──▶ dev is fine (development)
            │no
            ▼
Linux with gVisor? ──yes──▶ gvisor
            │
Need hardware isolation between boxes, have KVM? ──yes──▶ firecracker
            │no
            ▼
Run tsbox in a Linux VM (or WSL2) and use gvisor there.
```
