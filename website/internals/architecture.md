# Architecture

tsbox runs TypeScript code on Deno in isolation, similar to how Docker runs containers: with one command, hard
limits and controlled capabilities (SDKs). It is a CLI, a daemon and a Go library – all in one static binary.

## Overview

```
tsbox (CLI) ──HTTP/JSON over Unix socket or named pipe──▶ tsboxd ──▶ engine
 ├─ driver: gvisor | firecracker | dev
 ├─ SDK registry: log, kv, http, echo, inbox, cron, serve (bundled) + installed + local paths
 └─ box "bot" ── cgroup limits, one trust domain, labels
     ├─ tsbox-init (PID 1 in the sandbox)
     ├─ script "main" ── Deno, UID 10001, heap/RSS/threads/run time/watchdog, restart policy
     └─ script "cron" ── Deno, UID 10002
```

The same binary plays several roles: the CLI, the daemon (`tsbox daemon`), `tsbox-init` inside the box
(`__init`), and helpers (`__exec`, `__oomexec`, `__probe`, `__fcinit`, `__fcexec`). `tsbox.Init()` dispatches to
those roles – which is why embedding applications must call it first.

## Components

| Component | Location | Task |
|---|---|---|
| Engine | `tsbox.go`, `engine.go`, `box.go`, `sdkcall.go`, `logs.go` | box lifecycle, build, frame dispatch, SDK checks, restart policy, watchdog, events, logs, stats |
| tsboxd | `internal/daemon` | API, state per box (`tsboxd.json`), restore, autostart idle exit, event ring buffer |
| Client | `client/` (public) | Go client of the API, addresses |
| Project | `internal/project` | parser for `tsbox.json` |
| tsbox-init | `internal/initbox` | script processes, integrity, per-script limits, `sid` from the pipe |
| Drivers | `internal/driver/{gvisor,firecracker,dev,cgroup}` | start the sandbox, channel, stats, `cgroup.kill`, build sandbox |
| Firecracker guest | `internal/fcguest`, `internal/fcproto` | PID 1 in the microVM, vsock protocol host ↔ guest |
| Build | `internal/build` | `deno bundle --check --no-remote --no-npm`, boot entry, import map, artifact store, build cache |
| Protocol | `internal/proto`, `js/core/frames.ts` | frames `u32 BE \| JSON`, ≤ 1 MiB, strict |
| `@tsbox/core` | `js/core` | script side: console/stdout → log, heartbeat, `call`, `on`, `keepAlive`, `health`, `script` |
| SDK system | `manifest/`, `sdk/`, `internal/sdkreg`, `internal/providers/*`, `sdks/` | manifest, provider API, registry, built-in and external providers |

Box cgroups live below `/sys/fs/cgroup/tsbox/<8 hex digits of the state directory>/<box>`, so engines with different
state directories never share one.

## Life of a `tsbox run`

1. **CLI** parses flags into a `BoxSpec`, resolves paths, collects `env:` values and sends `POST /v1/boxes` with
   `attach` to tsboxd (starting it if needed).
2. **Engine** validates the spec, resolves SDKs (bundled, installed, path), checks grants and settings against the
   manifests and asks providers to validate grants.
3. **Build:** for each script, the build cache key (script directory, SDK modules, core, Deno version) is checked.
   On a miss, `deno bundle --check` runs – in a build sandbox (gVisor) or build microVM (Firecracker), or on the
   host (dev) – with an import map of `@tsbox/core` and the active SDK modules. The artifact goes into the
   content-addressed store.
4. **Driver** starts the sandbox with the box limits and `tsbox-init` as PID 1; init says `hello`.
5. **Engine** sends `start` per script; init checks the artifact's SHA-256, forks Deno with its own UID, rlimits and
   flags.
6. **Script** runs; `@tsbox/core` sends heartbeats, logs and SDK calls as frames. The engine checks every call and
   dispatches it to the provider.
7. **Exit:** init reports `exit` with the reason; the engine applies the restart policy, emits events and – in the
   foreground – streams everything back to the CLI.

## Project structure

```
tsbox.go engine.go box.go sdkcall.go logs.go   engine (public)
client/  sdk/  manifest/  kvstore/       API client, provider API, manifest, kv storage interface (public)
cmd/tsbox/                               CLI (+ internal roles), CLI E2E tests
internal/daemon                          tsboxd: API, state, socket/pipe
internal/logfile  internal/project      log files with rotation, tsbox.json
internal/profile  internal/fsutil       named profiles (rootfs), file helpers
internal/proto                           frames v2
internal/initbox                         tsbox-init
internal/driver/{gvisor,firecracker,dev,cgroup}   drivers, build sandbox / build microVM
internal/fcguest  internal/fcproto       PID 1 in the Firecracker microVM, vsock protocol
internal/build                           bundler, artifact store, build cache
internal/sdkreg                          registry, lock.json
internal/providers/{log,kv,httpp,cron,extproc}  built-in providers and the external-provider bridge
internal/denobin  internal/sdktest
js/core/                                 @tsbox/core
sdks/{log,kv,http,echo,inbox,cron,serve}/   bundled SDKs (embedded)
examples/  testdata/{scripts,attack,sdk,sdk-secret}/
scripts/                                 build-rootfs.sh, wsl-test.sh, fuzz.sh, release.sh
docs/                                    architecture notes, spikes
website/                                 this documentation site
```

## Background documents

The design rests on two experiments, documented in the repository:

- [gVisor spike](https://github.com/rif223/tsbox/blob/main/docs/gvisor-spike.md) – the gVisor experiments the
  design is based on
- [Firecracker compared with gVisor](https://github.com/rif223/tsbox/blob/main/docs/firecracker-test.md)

## Planned

- a public driver API (own isolation drivers outside the repository)
- an SDK index (finding and installing SDKs by name)
