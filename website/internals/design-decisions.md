# Design decisions

Why tsbox works the way it does. The full, continuously updated notes are in
[`docs/NOTES.md`](https://github.com/rif223/tsbox/blob/main/docs/NOTES.md).

## Daemon and access

- **A driver per box, no default.** One daemon runs boxes with every usable driver, like Docker's runtimes. Every
  box names its own driver, so a box never silently falls back to `dev`. Separate daemons per driver were a
  workaround with no gain in isolation – all drivers run under the same daemon user anyway. Drivers load on first use; a
  failed load is retried after 30 s, so a driver set up later works without a restart.
- **Named pipes on Windows** instead of AF_UNIX: `connect` on AF_UNIX failed with `WSAEINVAL` and left socket files
  behind. The pipe has a DACL for the user only; the client checks the server process's owner, so `env:` secrets
  never reach a foreign pipe.
- **No Windows service.** The only driver there is dev; a service would run scripts as SYSTEM. A logon entry runs
  `tsbox daemon start` instead.
- **No second daemon next to a stopped service** (Linux, macOS): it would hold boxes nobody looks for.
- **`env:` secrets in memory only.** The CLI sends only the named variables; tsboxd never falls back to its own
  environment.

## Build

- **Always `--check`.** An opt-in `--no-check` would save the type check (≈ 1.65 s of a ≈ 2 s build) but give up
  the guarantee that type errors abort, so it is not offered.
- **`--no-config --import-map`.** Otherwise Deno uses the nearest `deno.json` for modules in other directories,
  which bundled `@tsbox/core` twice and allowed imports of SDKs that were not activated.
- **Build sandbox.** Under gVisor and Firecracker the build runs without network as UID 65534 and sees only the
  script's directory, the SDK modules and `@tsbox/core`. esbuild comes from a read-only `DENO_DIR` filled once on
  the host.
- **Build cache** keyed over the cache version, `@tsbox/core`, the toolchain, the entry, all files of the script's
  directory, the import map and SDK directories. Above 5000 files or 64 MiB there is no cache; failed builds are
  never cached.
- **Parallel builds** of one box (at most 4), with a shared limit per engine: 4 with dev, 2 with gVisor and
  Firecracker (a single build may use up to 768 MiB).

## Boxes

- **`--overlay2=none` and an empty read-only `/tmp`** under gVisor: without its own entry, runsc mounts a writable
  tmpfs at `/tmp` that all scripts of a box share – found by the escape simulation.
- **`oom_score_adj` 500 via a helper** (`__oomexec`): in the OCI spec runsc applies it only to sentry and gofer, not
  to the systrap stubs – then the cgroup OOM hits the sentry (the whole box) instead of the largest script.
- **`running` on the first frame.** init forwards the first heartbeat of every start, so scripts that never log do
  not stay `starting`. `ready` stays opt-in.
- **Start boost opt-in**, because it softens the hard CPU limit.
- **Removing a box deletes its directory first** and forgets the box afterwards: if the directory cannot be
  deleted, the box stays listed and `rm` can be repeated.

## Firecracker

- **tsbox as PID 1 in the guest**, talking to the host only over vsock. Every guest connection first sends a
  greeting, because a connect that timed out in the guest may still arrive at the host.
- **Jailer by default when installed** (`TSBOX_FC_JAILER=0` turns it off), without `--new-pid-ns` (the jailer would fork and tsbox could not wait for the VMM).

## CLI

- **ASCII output only** – Windows PowerShell 5.1 garbles UTF-8 in pipes and redirections.
- `-h` prints help on stdout (exit 0); errors print one line, the usage line and a hint; unknown flags and commands
  get a suggestion.

## Platform pitfalls worth knowing

| Platform | Pitfall | Fix in tsbox |
|---|---|---|
| Windows | `deno bundle`'s esbuild service inherited pipe handles of parallel builds and hung `cmd.Wait` | `WaitDelay` and a job object with `KILL_ON_JOB_CLOSE` per build |
| Windows | virus scanners keep fresh files open → "Access is denied" on rename | renames with retries (≈ 4 s) |
| Windows | Go 1.26 binaries are charged a 32 MiB `.noptrbss` buffer as private memory | the dev driver subtracts the writable sections of the init binary: 86.8 → 57.1 MiB for one idle script |
| Windows | packaged apps (MSIX) virtualize `%LOCALAPPDATA%`; `os.RemoveAll` fails in merged directories | fallback removal with plain paths; `tsbox doctor` detects the redirection |
| WSL2 / AMD | a Windows update silently disabled nested virtualization | fixed by the next cumulative update |
| gVisor | since 20261102 `runsc` needs companion binaries | install the Debian package |
| gVisor kvm | box OOM ends the whole sandbox, runsc removes the cgroup at once | read `oom_kill` of the parent cgroup and report `oom` |
| gVisor systrap | "out of memory" on WSL kernel 6.6 | a test sandbox decides; fall back to kvm |
| macOS | `/var` is a symlink to `/private/var` | compare resolved paths |
| Firecracker | large build contexts broke the transfer | refuse contexts above 192 MiB with a clear message |
