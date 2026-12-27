# Threat model and invariants

## Attackers and assets

| Attacker | Can | Wants |
|---|---|---|
| **Script author** (the main one) | any TypeScript in a box; any bytes on its stdout; HTTP answers through the gateway (exposed boxes) | the host, other boxes and tenants, secrets of SDKs, the network behind the host |
| **Gateway client** | any HTTP request to exposed boxes | other boxes, the browser sessions of other applications on the same host name |
| **Local user with socket access** (group `tsbox`) | everything the API offers | counts as the user tsbox that runs tsboxd (as root if root runs it), like the `docker` group: not a boundary tsbox defends |

**Assets:** the host (root on it), other boxes and tenants (code, kv data, logs), secrets that only providers
hold (`env:`/`file:` values), the networks the host can reach, the availability of tsboxd and of other boxes.

## Trust zones

```
T0   host: tsboxd (engine; user tsbox, no capabilities), built-in providers,
     secrets, state                                                           trusted
T0c  CLI / API clients with access to the socket or pipe                     like the docker group (= rights of tsboxd)
T0'  external providers (host processes, installed by the operator)         trusted by the operator
═════ stdin/stdout of "runsc run" (frames) ═════════════════════════════════════════════════
T1   box (gVisor, --network=none, --host-uds=none, --overlay2=none, ro rootfs):
     tsbox-init as UID 0 of the sandbox, capabilities only SETUID/SETGID/KILL   considered compromisable
═════ pipes per script ═════════════════════════════════════════════════════════════════════
T2   script: runtime v8 (V8 jitless + V8 sandbox), quickjs (QuickJS-ng in wasmtime) or deno
     (--allow-read=<own artifact>, --no-remote --no-npm); own UID, no capabilities, no_new_privs,
     RLIMIT_NPROC, empty environment                                           untrusted
TB   build sandbox (gVisor or microVM, no network, UID 65534, sources ro, output via stdout;
     tsbox __bundle (esbuild) or deno bundle)                                  untrusted
```

The system daemon of `tsbox setup` runs as the **user tsbox without root**
([`docs/rootless-daemon.md`](https://github.com/rif223/tsbox/blob/main/docs/rootless-daemon.md)). A bug in
tsboxd itself is no longer root on the host. gVisor runs as `runsc --rootless`, so the sentry and gofer of
T1 run as host UID tsbox, not as host UID 0.

With the **firecracker** driver, T1 is a microVM instead of a gVisor sandbox: its own guest kernel, no network
device, only vsock to the host. On the host, every VMM process runs jailed: in a chroot with nothing but its
kernel, image and sockets, as its own UID/GID per VM, without capabilities. Under the system daemon the jail is
`tsbox __fcjail` (user, mount, PID, IPC, UTS and network namespaces, UIDs from tsbox's subordinate IDs). Under
root it is Firecracker's jailer whenever that is installed. A VMM escape lands as an unprivileged user in an
almost empty directory. Everything the guest sends over vsock (frames, stats, build results) is untrusted and
size-bounded.

**Runtimes.** T2 is the operator's choice per daemon and tenant (`--allow-runtime`, `--tenant-runtime`;
[runtimes](/guide/runtimes)). `v8` and `quickjs` expose no file system, network, process, environment, FFI,
WebAssembly or SharedArrayBuffer to the script; the artifact is read before any script code runs. `v8` runs
V8 without JIT and with the V8 sandbox, `quickjs` runs an interpreter inside wasmtime (a memory-safety bug of
the engine stays inside the WebAssembly instance). `deno` is opt-in (`--allow-runtime …,deno`). The platform is
as strong as the weakest allowed runtime; the driver stays the isolation boundary in every case.

**Snapshot starts** (opt-in, Firecracker only, [snapshots](/operations/snapshots)) restore microVMs from a snapshot of a
prewarmed box that never ran a script: no data of another box can be in it. Every restore gets fresh entropy
before any script runs; snapshot files are root-only, hashed and verified.

The **gateway** (zone T0, inside tsboxd) is the only way in for HTTP. WebSocket connections end in the
gateway too ([WebSockets](/guide/websockets)): the box sees messages as frames, never a socket. It hands requests to exposed boxes as
frames, drops `Cookie` and – when the serve token was checked – `Authorization`, and lets a box redirect only
within the gateway's origin.

## Supported configurations

| Configuration | For untrusted code? |
|---|---|
| system daemon + `gvisor` | yes |
| system daemon + `firecracker` (user-namespace jail; as root: with the jailer installed) | yes – strongest separation between boxes |
| `firecracker` as root without the jailer (`TSBOX_FC_JAILER=0`) | not recommended: a VMM escape is root on the host |
| `dev` driver (any daemon or the Go API) | **no** – Deno's permissions are the only boundary; the system daemon refuses it unless `--allow-dev-driver` |
| gateway on a non-loopback address without a serve token | only for boxes meant to be public; put a TLS proxy in front |

Everything else on this page assumes one of the "yes" rows.

tsbox assumes that **the script is hostile** and that **tsbox-init inside the box may be compromised**. The host
therefore trusts nothing that comes out of a box except what it can verify from the channel itself.

## Invariants

| # | Invariant | Enforcement | Evidence |
|---|---|---|---|
| I1 | Identity only from the channel | box = the driver's pipe, script = init's pipe; the `sid` in the frame is overwritten | E2E `TestIdentityAndStop`, fuzz |
| I2 | No secret in the box | config stays on the host, `start` frame without secrets, init environment empty; tsboxd stores only references, `env:` values in memory only | `TestSecretsNotPersisted`, `TestCanaryInBoxMemory` (memory of all box processes incl. the sentry's memfd, with positive control) |
| I3 | Box without network and without ports | `runsc --network=none`; Deno without `--allow-net`; the gateway hands requests in as frames | `TestSiblingsAndNetwork` (TCP, UDP, DNS with a native process) |
| I4 | Script only with its own artifact; no env/write/run/ffi/sys/net | Deno flags, empty environment, own UID | `TestEscape` (incl. `node:`, dynamic imports, workers) |
| I5 | Bytes from the box do not crash the host | strict codec, `recover` for providers; sizes without NaN/Inf | 21 fuzz targets for all parsers |
| I6 | DoS stays in the box or script | cgroup (no swap, cpu, pids), the kernel OOM hits the largest script, box watchdog with `cgroup.kill`; per script heap, RSS, threads, run time, watchdog; every queue bounded; host OOM hits boxes first | `TestLimits`, `TestThreads`, `TestBoxOOM`, `TestOOMScoreAdj`, `TestLoadManyBoxes` |
| I7 | SDK calls only within the grants | core + provider, default: deny | `TestSDK*`, provider unit tests |
| I8 | No writable path in the box | ro rootfs without overlay, `/tmp` empty and ro, no rw mounts | `TestProfile`, `TestSiblingsAndNetwork` |
| I9 | Only checked artifacts run | content-addressed, init checks SHA-256 before every start | `TestIntegrity` |
| I10 | Build without network and without host write access | build sandbox (gVisor) or `--no-remote --no-npm` (dev) | `TestBuildSandbox`, build unit tests |
| I11 | Scripts of one box cannot reach each other | own UID, no ptrace/kill; `cmdline`/`status` stay readable (gVisor ignores `hidepid`) | `TestSiblingsAndNetwork` |
| I12 | Only authorized users control tsboxd | socket 0600 (user) or 0660 `tsbox:tsbox` (system), directories 0700/0750 with owner check; Windows: named pipe with a DACL for the user only, the client checks the owner of the pipe server | `TestAutostartIdleAndPerms` |
| I13 | No unisolated box under the root daemon | the system daemon refuses the dev driver unless `--allow-dev-driver` | `TestRequireIsolation`, `TestDriverRequireIsolation` |
| I14 | A VMM escape is not root | system daemon: `tsbox __fcjail`, as root: the jailer by default when installed; chroot and own UID per VM, no capabilities | `TestFirecrackerJail`, Firecracker E2E with the jailer, `scripts/test-systemd-unit.sh` (no box process is root) |
| I15 | A bug in tsboxd is not root | the system daemon runs as the user tsbox without capabilities, `runsc --rootless`, cgroups delegated by systemd, hardened unit | `scripts/test-systemd-unit.sh` (CI job `systemd`) |
| I15 | The gateway leaks nothing to a box and is no redirector | `Cookie` dropped, `Authorization` dropped after the token check, cross-origin `Location` dropped | `TestServeTokenAndRoundRobin`, `TestForwardHeader`, `TestGatewayLocation` |

## How it is tested

- **Attack suite** (`testdata/attack`): env, files, network, run, ffi, sys, `node:` modules, dynamic imports,
  workers. Under gVisor and Firecracker additionally an **escape simulation**: a native process with its own UID
  tries kill/ptrace/environ/mem of its siblings, init, `setuid(0)`, every write path and TCP, UDP and DNS – and
  must fail at all of them.
- **Canary in the box memory:** a secret that only the provider on the host has is searched as ASCII, UTF-16LE
  and base64 in the memory of all host processes of the box (under gVisor including the sentry's memfd, under
  Firecracker the VM's memory); a marker passed on purpose must be found (positive control).
- **Fuzzing:** 21 targets – frames, manifest, grants, `tsbox.json`, log files, kv store, HTTP requests and host
  patterns, provider frames, `lock.json`, daemon state and API requests, cgroup files, `/proc` parsers, NDJSON,
  the Go provider router, CLI flags. They run in CI.
- **Load test:** many boxes × scripts × kv rounds next to a box under full load; every line must belong to the
  right box and script.

See [Testing](/internals/testing).
