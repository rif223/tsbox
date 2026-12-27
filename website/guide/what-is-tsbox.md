# What is tsbox?

tsbox runs TypeScript code on [Deno](https://deno.com) in isolation – similar to how Docker runs containers: with
one command, hard limits and controlled capabilities. It can be used as a **CLI**, as a **daemon** with a local
API (`tsboxd`) and as a **Go library**.

```bash
tsbox run hello.ts --driver gvisor
```

## The idea in three lines

- One **gVisor** sandbox (or, opt-in, one **Firecracker** microVM) with hard limits per **box**.
- Inside it one Deno process per **script**, with its own UID and its own limits.
- The only channel is stdin/stdout – no network, no writable host path. Everything a script may do outside its
  box goes through an **SDK** with explicit **grants**.

```
tsbox (CLI) ──HTTP/JSON over Unix socket or named pipe──▶ tsboxd ──▶ engine
 ├─ driver: gvisor | firecracker | dev
 ├─ SDK registry: log, kv, http, inbox, cron, serve, echo + installed + local paths
 └─ box "bot" ── cgroup limits, one trust domain, labels
     ├─ tsbox-init (PID 1 in the sandbox)
     ├─ script "main" ── Deno, UID 10001, heap/RSS/threads/run time/watchdog, restart policy
     └─ script "cron" ── Deno, UID 10002
```

## Why not just Deno permissions?

Deno's permission flags (`--allow-net`, `--allow-read`, …) are a good first line, but they live in the same
process and kernel as the host. tsbox adds a second, independent boundary:

| | Deno permissions | tsbox (gvisor / firecracker) |
|---|---|---|
| Boundary | the Deno runtime | a user-space kernel (gVisor) or a hardware VM (Firecracker) |
| Network | allow-list per host | **no network at all**; HTTP only through the `http` SDK on the host |
| Files | allow-list per path | read-only rootfs, only the script's own artifact |
| Resources | none | hard memory, CPU, PIDs, heap, RSS, threads, run time, watchdog |
| Secrets | in the process environment | **never in the box**; SDK providers use them on the host |
| Lifecycle | none | restart policies, circuit breaker, health checks, logs, metrics |

## Why not just Docker?

You could put each script in a container – tsbox is designed for the case where *the script is the unit*:

- **Seconds, not images.** `tsbox run bot.ts` bundles, type-checks and starts a script; unchanged scripts come
  from a content-addressed build cache in under a millisecond.
- **Capabilities instead of networking.** A box has no network interface. What a script may do is expressed as
  SDK grants (`http:host=api.github.com`, `cron:schedule=@daily`), checked by the host on every call.
- **Many scripts per box,** each with its own UID and limits, sharing one sandbox.
- **Secrets stay outside.** Configuration such as API tokens is referenced as `env:NAME` or `file:path` and used
  only by the provider on the host.

## Terms

| Term | Meaning | Docker analogy |
|---|---|---|
| **Box** | Isolated environment with hard limits (RAM, CPU, PIDs), one trust domain | container |
| **Script** | TS entry point in a box, built into an artifact, runs as its own Deno process with its own UID | process in the container |
| **Artifact** | Bundled JS in a content-addressed store (SHA-256) | image layer |
| **SDK** | Capability made of a manifest, a TS module and a provider | volume / network plugin |
| **Provider** | Host side of an SDK: built-in (Go) or an external process (any language) | Docker plugin |
| **Grant** | Right of an SDK granted at start, e.g. `http:host=api.github.com` | `-v`, `-p` |
| **Driver** | Isolation technology: `gvisor`, `firecracker` or `dev` (not isolated) | runtime (runc / runsc) |
| **Profile** | A rootfs (Debian minbase + Deno), e.g. for a different Deno version | base image |
| **tsboxd** | Daemon with a local API, persistent state and log files | dockerd |
| **Project** | `tsbox.json` with several boxes, `tsbox up` / `down` | Compose project |
| **Storage** | Storage area of stateful SDKs (kv), default = box name | named volume |

Read more in [Core concepts](./concepts).

## Status

tsbox is **pre-1.0** (current version: 0.10.1). APIs and file formats may still change between minor versions –
see the [changelog](/changelog). Only the latest version gets security fixes.

::: warning Platform support
Isolation needs **Linux**: `gvisor` (amd64, arm64) or `firecracker` (with KVM). On Windows and macOS only the
`dev` driver exists, which does **not** isolate – use it for development and trusted code only.
:::
