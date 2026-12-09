# tsboxd without root

Status: implemented for the systemd unit of `tsbox setup`, including uploaded build contexts (last section). Measured on Ubuntu 24.04 (systemd 255, runsc 20261026.0, Firecracker 1.x, WSL2 kernel 6.6 with
KVM); the CI job `systemd` checks the same on a GitHub runner.

## Goal

Until 0.8.x `tsbox daemon --system` ran as root, and `systemd-analyze security tsboxd` rated it 7.0. A bug in
tsboxd (HTTP API, gateway, frame parser, providers) meant root on the host. Now tsboxd runs as the system user
`tsbox` with no capabilities. The boxes stay at least as isolated as before.

## Model

| | as root (library, tests, old unit) | as the user tsbox (unit of `tsbox setup`) |
|---|---|---|
| tsboxd | UID 0 | UID tsbox, no capabilities, group tsbox (socket), member of /dev/kvm's group |
| cgroups | `/sys/fs/cgroup/tsbox/<hash>/<box>` | `<tsboxd.service>/tsbox/<hash>/<box>`, delegated by systemd (`Delegate=yes`) |
| gVisor | runsc; sentry and gofer run as **host UID 0** in a user namespace that maps all UIDs 1:1 | `runsc --rootless`: sentry and gofer run as **UID tsbox** in a user namespace that maps only that UID |
| Firecracker | jailer: chroot, mount namespace, UID/GID 63000+n per VM | `tsbox __fcjail`: the same chroot, user/mount/PID/IPC/UTS/network namespaces, UID/GID 63000+n per VM (subordinate IDs), only /dev/kvm's group, no capabilities, `no_new_privs` |
| oom_score_adj | `__oomexec` raises boxes to 500 | the same (raising needs no privilege) |

### cgroups

Without root, tsboxd can create cgroups only in a subtree it owns. With `Delegate=yes` systemd hands the
service's cgroup to the user tsbox. cgroup v2 enables controllers for the children of a cgroup only while
that cgroup has no processes of its own. So tsboxd first moves itself into `<service>/daemon`
(`cgroup.Delegated`, the same as `DelegateSubgroup=daemon` on systemd ≥ 254, which Ubuntu 22.04 lacks). It
then enables cpu, memory and pids for `<service>/tsbox/<hash>`. It never takes over a cgroup that holds other
processes, such as the scope of a login shell. One side effect: `systemctl stop tsboxd` now also kills the
boxes, which were outside the service before. They ended with the daemon anyway, because their stdio pipes
belong to it.

### gVisor

`runsc --rootless` (measured):

- Sentry and gofer run as the daemon's UID in a user namespace with the single mapping `0 → tsbox`. As root,
  runsc maps all UIDs 1:1, so the sentry was host UID 0 (with capabilities only in its own namespace).
  After a sentry escape plus a seccomp bypass, the attacker now holds an unprivileged UID instead of one that
  owns `/etc`.
- `--network=none`, `--directfs`, `--host-uds=none`, `--overlay2=none`, read-only bind mounts of artifacts and
  init, the read-only rootfs, and the systrap and kvm platforms all work unchanged.
- Rootless runsc **ignores `cgroupsPath`**. tsboxd therefore creates the box cgroup itself, sets the same
  limits (memory.max, memory.swap.max=0, cpu.max, pids.max) and starts runsc into it (`CgroupFD`). Sentry,
  gofer and the systrap stubs inherit it. `cgroup.kill`, the stats and OOM detection work as before.
  `TestBoxOOM`'s case was measured: oom_kill=1 at a 128 MiB limit.
- As root, runsc creates missing mount points (`/denodir`, `/work`, `/src`, …) in the host rootfs. Rootless,
  it may not, because the rootfs belongs to root ("mkdir /proc/fs/root/denodir: permission denied", found by
  the CI job `systemd`). `build-rootfs.sh` and `tsbox setup` create them (`gvisor.MountPoints`), the variable
  `/sdk/<n>` of a build go below a tmpfs at `/sdk`, and rootless gVisor refuses a rootfs without them with a
  hint.
- Inside the sandbox, rootfs files owned by root appear as owned by `nobody`. The scripts never had more than
  the "other" bits anyway.

### Firecracker

The jailer needs real root (chroot, mknod, setuid), so tsboxd builds the same jail itself:

1. tsboxd prepares the chroot (`<state>/firecracker/jail/firecracker/<id>/root`) like the jailer: hard links
   of kernel and image, a copy of the firecracker binary, `vm.json`, the vsock sockets, and mount points for
   `/dev/kvm` and `/dev/urandom`. Parent directories are 0700 tsbox.
2. It starts `tsbox __fcjail` with `CLONE_NEWUSER|NEWNS|NEWPID|NEWIPC|NEWUTS|NEWNET` into the VM's cgroup.
3. `newuidmap`/`newgidmap` (package uidmap, setuid root, the same tools rootless podman uses) map
   `0 → tsbox, 1 → 63000+n` and `0 → tsbox's group, 1 → 63000+n, 2 → /dev/kvm's group`. The ranges come from
   `/etc/subuid` and `/etc/subgid`; `tsbox setup` adds `63000-63999` and /dev/kvm's GID.
4. `__fcjail` executes itself again (only now is it UID 0 of the namespace with capabilities). It makes the
   mounts private, bind-mounts the devices, hands the chroot to the VM's group, runs `pivot_root`, sets
   groups `[kvm]`, UID/GID 1 and `no_new_privs`, and executes `/firecracker`.

Measured: the VMM runs as 63000/63000, its only supplementary group is kvm, CapEff is 0, NoNewPrivs is 1,
its root shows only the chroot, it has its own PID and network namespaces, and oom_score_adj is 500. That
is the jailer's isolation plus PID and network namespaces.

### The unit

The new hardening is the user itself plus `ProtectSystem=strict` (writable: `/var/lib/tsbox`, `/tmp`,
`/run/tsbox`), `ProtectHome=read-only`, `PrivateIPC`, `RemoveIPC`, `ProtectProc=invisible`,
`DevicePolicy=closed` with `DeviceAllow=/dev/kvm rw`, a syscall deny list (clock, cpu-emulation, module,
obsolete, raw-io, reboot, swap) and a capability *allow* list. The allow list only bounds what runsc and
`__fcjail` may hold inside their own user namespaces; tsboxd itself has no capabilities. The rating drops
from 7.0 to 4.8 ("OK").

Tried and dropped:

| Setting | Why not |
|---|---|
| `NoNewPrivileges=yes` | newuidmap/newgidmap are setuid root. On systemd 255 the other seccomp settings do *not* imply it for `User=` services (measured). |
| `RestrictNamespaces=` | systemd then answers `clone3` with ENOSYS, and Go needs `clone3` to start a process into a cgroup (`CgroupFD`). |
| `ProcSubset=pid` | runsc reads `/proc/meminfo`. |
| `PrivateTmp=yes`, `ProtectHome=yes` | `file:` secrets and boxes from before the uploaded contexts are read by path (last section). |
| `ProtectControlGroups`, `PrivateDevices`, `MemoryDenyWriteExecute`, `UMask=0077` | box cgroups, /dev/kvm, Deno's JIT, images that the VMMs' UIDs must read |

On Ubuntu ≥ 23.10 (`kernel.apparmor_restrict_unprivileged_userns=1`), unprivileged user namespaces need an
AppArmor profile that allows them. `tsbox setup` writes `/etc/apparmor.d/tsbox` with `userns,` for the tsbox
binary and runsc (unconfined otherwise).

Firecracker builds the guest's ext4 image with `mkfs.ext4 -d`, which must read every file of the rootfs. A
Debian rootfs has a few files only root may read (shadow, gshadow, lock files, the ldconfig cache, `/root`).
`tsbox setup` and `build-rootfs.sh` remove those files and open the directories. Nothing in a box uses them.

## The clients' files: uploaded build contexts

Until now tsboxd read a script's entry and its directory (the build context) **by path, with its own
rights**, on every (re)start. As root it could read everything; that is why the group tsbox "counted as
root": a member could have any file on the host bundled. As the user tsbox, scripts in home directories
(Ubuntu creates them 0750) would no longer be readable.

So the client now sends the context (package `internal/buildctx`, `client.UploadContexts`):

1. The CLI packs the script's directory with **its user's rights** into a deterministic tar (sorted,
   without times or owners; symlinks only within the directory, the same rules as the transfer into a
   Firecracker build) and computes its SHA-256.
2. `HEAD /v1/contexts/<sha256>`: if tsboxd already has that content, nothing is sent. Otherwise it uploads
   it with `PUT /v1/contexts/<sha256>`. tsboxd unpacks it to `<state>/contexts/<sha256>/`: only files and
   directories with relative names, 0644/0755, within 192 MiB and 20000 files, and only if the content
   matches the hash.
3. `ScriptSpec.Context` names the hash; `Entry` keeps the original path for `inspect` and the logs. The
   engine builds `<context>/<file name of Entry>`, so the build sandbox sees the same tree as before.
4. Restarts, including after a reboot, build from the snapshot. Edited files take effect with the next
   `tsbox run`/`up`/update, as with `docker build`.
5. A context no box refers to any more is removed after 15 minutes (on remove, update and daemon start).

The **system daemon refuses new specifications without a context**: it reads no script by path. Boxes
created before this change keep their path and are still read with the rights of tsbox (an unreadable one
is refused with a hint; a `tsbox up`/update uploads it). The user daemon and the Go library accept both.

`file:` secrets stay references that tsboxd reads at start, so that the state never holds secret values.
A secret file has to be readable for tsbox (`setfacl -m u:tsbox:r <file>`): the operator shares it on
purpose.
