# Firecracker

The `firecracker` driver runs every box in its own [Firecracker](https://firecracker-microvm.github.io/) microVM –
hardware virtualization as the boundary between boxes and the host. It is opt-in: a
box must ask for it with `--driver firecracker`.

## Requirements

- Linux amd64 or arm64 with **`/dev/kvm`**
- root (the system daemon)
- the `firecracker` binary (`TSBOX_FIRECRACKER`, default from `PATH`)
- a guest kernel (`TSBOX_FC_KERNEL`, default `/var/lib/tsbox/firecracker/vmlinux`)
- `e2fsprogs` (to build the rootfs image)
- the same rootfs as gVisor

## Setup

```bash
sudo tsbox setup --firecracker
tsbox doctor
```

installs the Firecracker binary, the jailer and a guest kernel. On x86_64 the kernel is tsbox's own
reproducible build (`scripts/build-kernel.sh`: Linux 6.1 with Firecracker's CI configuration; release
`guest-kernel-<version>`, verifiable with `gh attestation verify`); on arm64 it comes from Firecracker's CI
images. Release and
kernel are pinned in tsbox: setup checks the downloads against SHA-256 values built into the tsbox binary, not
against a hash file from the same server. `TSBOX_FC_VERSION=latest` (or a tag) installs another release
instead; those downloads are only checked against the release's own hash file.

```bash
tsbox run bot.ts --driver firecracker
```

## How it works

```
host                                         microVM (one per box)
────                                         ───────────────────────────────────────────
tsboxd ──vsock──▶ tsbox (__fcinit, PID 1) ── cgroup with the box limits
                                             ├─ tsbox-init
                                             ├─ script "main" (Deno, own UID)
                                             └─ script "cron" (Deno, own UID)
```

- tsbox is PID 1 in the guest. Host and guest talk **only over vsock**: setup, the init channel and stats.
- Read-only rootfs image, `/proc` with `hidepid=2`, minimal `/dev`, empty read-only `/tmp`.
- Hardening sysctls: no user namespaces, no unprivileged BPF.
- **No network device.**
- The box limits are a cgroup inside the guest: on OOM the guest kernel ends the largest script.
- The host cgroup of the VM enforces the CPU limit (and the start boost).
- VM RAM = box memory + 64 MiB. On the host every VM also needs its guest kernel and its own page cache of the
  Deno binary (about 60 MiB).
- Builds run in a **build microVM**. It receives the script's whole directory (limit 192 MiB).

## Jailer

With the jailer, every VMM process additionally runs in a chroot with its own UID/GID (from 63000) and its own
mount namespace. tsbox uses it by default when `jailer` is on the `PATH` (`tsbox setup --firecracker` installs
it); without it, every VMM runs as root on the host and `tsbox doctor` warns:

```bash
tsbox daemon --system                                    # jailer from PATH, if installed
tsbox daemon --system --fc-jailer /usr/local/bin/jailer  # a specific jailer
TSBOX_FC_JAILER=0 tsbox daemon --system                  # without jailer (not recommended)
```

## When to choose it

| | gvisor | firecracker |
|---|---|---|
| Boundary | user-space kernel (syscall interception) | hardware virtualization |
| Box start | ≈ 1.2 s | ≈ 1.0 s |
| Memory per box | lower | higher (guest kernel, page cache) |
| Script RSS limit | approximate | exact (real guest kernel) |
| Needs | gVisor | KVM |

Choose Firecracker when boxes run code from **different, mutually distrusting parties** on one host and you have
KVM. See [Benchmarks](/internals/benchmarks).

## Known limits

- Tested nested under Windows (AMD, WSL2) and on GitHub runners (amd64 with KVM); a run on Linux on bare metal and
  on aarch64 is still missing.
- WSL2 on Windows on ARM has no nested virtualization – Firecracker is not possible there.
