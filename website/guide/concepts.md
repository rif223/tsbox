# Core concepts

## Box

A **box** is an isolated environment with hard limits on memory, CPU and processes. It is exactly one sandbox:
one gVisor sandbox, one Firecracker microVM, or – with the `dev` driver – a group of host processes.

- A box is **one trust domain**: scripts in the same box are separated (own UIDs), but they should not hold
  secrets from each other. Put code that must not see each other into separate boxes.
- A box has **no network** and **no port**. Its only channel is stdin/stdout to the host.
- Box names match `[a-z0-9-]{1,48}`; `tsbox run` derives one from the file name plus a random suffix
  (`hello-3fa2c1`) unless you pass `--name`.
- A box keeps the **driver** it was created with.

## Script

A **script** is a TypeScript entry point inside a box. tsbox bundles it (with type checking) into one JavaScript
**artifact**, stores it under its SHA-256 and runs it as its own Deno process:

- with its own UID (`10001`, `10002`, …), no capabilities, `no_new_privs`, an empty environment;
- with `--allow-read` for its own artifact only – no env, write, run, ffi, sys or net permission;
- with its own limits (heap, RSS, threads, run time, watchdog) and its own restart policy.

Before every start, tsbox-init checks the artifact's hash. Script names match `[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}`.

## SDK, provider and grant

Everything a script does outside its box is an **SDK call**:

```
script ──call("http","fetch",{url})──▶ core checks ──▶ provider (host) ──▶ network
       ◀──────────── result or SdkError ────────────
```

An **SDK** has three parts:

| Part | Where | Example |
|---|---|---|
| Manifest `tsbox-sdk.json` | host | methods, limits per method, rights, settings |
| TS module `mod.ts` | in the script | `import { fetch } from "@tsbox/http"` |
| Provider | host | built-in Go code or an external process |

A **grant** is a right given by whoever starts the box – never by the script:

```bash
--sdk http --grant http:host=api.github.com --grant 'http:host=*.example.org'
--sdk cron --grant 'cron:schedule=nightly=0 3 * * *'
```

Before every call the core checks that the SDK is active, the method exists, the right is granted, the parameters
are small enough, and the rate and concurrency limits hold. See [Using SDKs and grants](./sdks-and-grants).

## Driver

| Driver | Platforms | Isolation |
|---|---|---|
| `gvisor` | Linux amd64/arm64 | gVisor user-space kernel – **isolated** |
| `firecracker` | Linux with KVM | one microVM per box – **isolated**, opt-in |
| `dev` | Linux, Windows, macOS | **none** – only Deno's permissions |

One daemon runs boxes with every driver usable on the machine. See [Drivers and isolation](./drivers).

## tsboxd

The daemon keeps boxes running, restores them after a restart, writes their logs and exposes a local API over a
Unix socket (Linux, macOS) or a named pipe (Windows). Access to it is like access to the Docker socket: whoever
can reach it can start boxes with the daemon's rights. See [Running tsboxd](/operations/daemon).

## Storage

Stateful SDKs (`kv`) keep data per **storage area** and script. `tsbox run` uses the script's file name as the
storage area; boxes from `tsbox.json` and the Go API use the box name (`<project>-<box>` in a project); pass `--storage <name>` (or
`"storage"` in `tsbox.json`) to share it between boxes or keep it across renames. Data
survives `tsbox rm` (without `--data`) and `tsbox down`.

## Project

A `tsbox.json` describes several boxes; `tsbox up` creates, updates and removes boxes to match the file.
Boxes are named `<project>-<box>`. See [Projects](./projects).

## Lifecycle at a glance

```
pending ─▶ starting ─▶ running ─▶ ready (opt-in) ─▶ exited
                         │                              │
                         └────────── backoff ◀──────────┘  (restart policy)
                                        │
                                     broken  (circuit breaker: too many failures)
```

See [Restarts and lifecycle](./lifecycle).
