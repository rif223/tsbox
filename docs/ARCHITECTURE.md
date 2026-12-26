# tsbox – Architecture

tsbox runs TypeScript code in isolation (on V8, QuickJS or Deno, [runtimes.md](runtimes.md)), similar to how Docker runs containers: with one command, hard
limits and controlled capabilities (SDKs). It can be used as a CLI and as a Go library.

**Status marks:** ✅ implemented and tested · 🟡 with limitations · ⬜ planned

Measurements, design decisions and known limits: [NOTES.md](NOTES.md); the gVisor experiments the design rests
on: [gvisor-spike.md](gvisor-spike.md); Firecracker compared with gVisor: [firecracker-test.md](firecracker-test.md).

---

## 1. Terms

| Term | Meaning | Docker analogy |
|---|---|---|
| **Box** | Isolated environment with hard limits (RAM, CPU, PIDs), one trust domain. Exactly one sandbox under gVisor | container |
| **Script** | TS entry point in a box, built into an artifact (SHA-256), runs as its own runtime process (`v8`, `quickjs` or `deno`) with its own UID | process in the container |
| **Artifact** | Bundled JS in the content-addressed store `<state>/artifacts/sha256/<hash>.js` | image layer |
| **SDK** | Capability made of manifest, TS module and provider | volume/network plugin |
| **Provider** | Host side of an SDK: built-in (Go) or external process (any language, frames over stdio) | Docker plugin, LSP server |
| **Grant** | Right of an SDK granted explicitly at start, e.g. `http:host=api.github.com` | `-v`, `-p` |
| **Driver** | Isolation technology: `gvisor` (Linux, isolated), `firecracker` (Linux with KVM, one microVM per box, isolated, opt-in), `dev` (all systems, **not** isolated) | runtime (runc/runsc) |
| **Rootfs/profile** | Debian minbase + the runtimes and their list `/etc/tsbox/runtime.json`, optionally Deno (`scripts/build-rootfs.sh`); `default` = `TSBOX_ROOTFS`, further named profiles at `TSBOX_PROFILES/<name>` (e.g. other runtimes or a different Deno version), fingerprint in `doctor` and `BoxStatus` | base image |
| **tsboxd** | Daemon with a local API (Unix socket or named pipe), persistent state and log files | dockerd |
| **Project** | `tsbox.json` with several boxes, `tsbox up`/`down` | Compose project |
| **Storage** | Storage area of stateful SDKs (kv), default = box name | named volume |

```
tsbox (CLI) ──HTTP/JSON over Unix socket or named pipe──▶ tsboxd ──▶ engine
 ├─ driver: gvisor | firecracker | dev
 ├─ SDK registry: log, kv, http, echo, inbox, cron (bundled) + installed + local paths
 └─ box "bot" ── cgroup limits, one trust domain, labels
     ├─ tsbox-init (PID 1 in the sandbox)
     ├─ script "main" ── runtime, UID 10001, heap/RSS/threads/run time/watchdog, restart policy
     └─ script "cron" ── runtime, UID 10002
```

## 2. Components and trust zones

```
T0   host: tsboxd (engine), built-in providers, secrets, state              trusted
T0c  CLI / API clients with access to the socket or pipe                     like the docker group (= rights of tsboxd)
T0'  external providers (host processes, installed by the operator)         trusted by the operator
═════ stdin/stdout of "runsc run" (frames) ═════════════════════════════════════════════════
T1   box (gVisor, --network=none, --host-uds=none, --overlay2=none, ro rootfs):
     tsbox-init as UID 0 of the sandbox, capabilities only SETUID/SETGID/KILL   considered compromisable
═════ pipes per script ═════════════════════════════════════════════════════════════════════
T2   script: runtime (v8 jitless + V8 sandbox | quickjs in wasmtime | deno), own UID, no capabilities,
     no_new_privs, RLIMIT_NPROC, empty environment, only its own artifact (deno: --allow-read=<artifact>,
     --no-remote --no-npm --no-config --no-lock)                                 untrusted
TB   build sandbox (gVisor or Firecracker build VM, esbuild or deno bundle, no network, UID 65534, sources ro, output via stdout)  untrusted
```

| Component | Location | Task |
|---|---|---|
| Engine | `tsbox.go`, `engine.go`, `box.go`, `sdkcall.go`, `logs.go` | box lifecycle, build, frame dispatch, SDK checks, restart policy, watchdog, events, logs (files + `Box.Logs`), stats |
| tsboxd | `internal/daemon` (role `tsbox daemon`) | API, state per box (`tsboxd.json`), restore, autostart idle exit, event ring buffer |
| Client | `client/` (public) | Go client of the API, addresses (`Hosts`, `UserHost`) |
| Project | `internal/project` | parser for `tsbox.json` |
| tsbox-init | `internal/initbox` (role `tsbox __init` of the same binary) | script processes, integrity, per-script limits, `sid` from the pipe |
| Drivers | `internal/driver/{gvisor,firecracker,dev,cgroup}` | start the sandbox, channel, stats, `cgroup.kill`, build sandbox; box cgroups below `/sys/fs/cgroup/tsbox/<8 hex digits of the state directory>/<box>`, so engines with different state directories never share one |
| Guest of the firecracker driver | `internal/fcguest`, `internal/fcproto` | PID 1 in the microVM (`__fcinit`), rights before exec (`__fcexec`), vsock protocol host ↔ guest |
| Build | `internal/build` | esbuild (`tsbox __bundle`, runtimes `v8`/`quickjs`) or `deno bundle --check --no-remote --no-npm` (runtime `deno`), boot entry, import map, artifact store, build cache by input hash |
| Protocol | `internal/proto`, `js/core/frames.ts` | frames `u32 BE | JSON`, ≤ 1 MiB, strict |
| `@tsbox/core` | `js/core` | script side: console/stdout → log, heartbeat, `call`, `on`, `keepAlive`, `health`, `script` |
| SDK system | `manifest/`, `sdk/`, `internal/sdkreg`, `internal/providers/*`, `sdks/` | manifest, provider API, registry, built-in and external providers |

## 3. CLI

```bash
tsbox run <script.ts> [--mem 128Mi --cpu 0.5 --pids 64 --start-cpu 0]    # box
                      [--heap 64Mi --rss 0 --threads 32 --timeout 0 --watchdog 10s]  # script
                      [--restart no|on-failure[:n]|always] --driver gvisor|firecracker|dev
                      [--health-interval 30s --health-timeout 5s --health-retries 3 --health-start-period 0
                       --on-unhealthy none|restart]                                 # health check
                      [--profile <name>] [--expose]                     # --expose: reachable at /<box>/ of the gateway
                      [--sdk <name|path> …] [--grant <sdk>:<right>=<value> …]
                      [--sdk-config <sdk>:<name>=<value> …] [--storage <name>] [--params '<json>' | --params-file <file>] [-q]
                      [-d [--rm]] [--name <box>]
tsbox ps [-a] [--json]
tsbox logs [-f] [--since 10m|<RFC3339>] [--script <name>] [-n <lines>] [-t] <box>
tsbox stats [--json] [--no-stream] [<box>]     # live table BOX SCRIPT STATE RAM/LIMIT CPU PIDS RESTARTS UPTIME
tsbox stop [-t 5s] | start | restart [-t] | rm [-f] <box> …
tsbox inspect <box> …                          # JSON without secret values
tsbox update [--spec box.json | --mem --cpu --pids --entry --params --script] [-t 5s] <box>   # rebuild, then swap
tsbox emit [--script <name>] <box> <topic> [<json>] | emit --event <sdk>:<event> <box> [<json>]
tsbox health [--script <name>] [--json] <box>   # run the health checks now; exit code 0 only if all passed
tsbox events [--since] [--box] [--json]
tsbox up [-d] [-f tsbox.json] | down [-f tsbox.json]
tsbox daemon [--system] [--socket] [--idle 0] [--rootfs] [--profiles] [--platform systrap|kvm] [--fc-kernel] [--fc-jailer] [--oom-score-adj 500] [--group tsbox]
             [--tenant-label tenant --tenant-quota boxes=10,memory=2Gi,cpu=4,pids=1024] [--metrics-addr 127.0.0.1:9464]   # tsboxd
tsbox daemon start                       # user daemon in the background without idle exit
tsbox daemon stop [-f]                   # end the user daemon (-f: also with running boxes)
tsbox doctor | setup [--dry-run] [--no-rootfs] [--no-systemd] [--firecracker] [--force] | setup --remove
tsbox check <script.ts> [--sdk …]       # build with type checking and SDK checks, without starting
tsbox types [--sdk …]                   # deno.json + .tsbox/types for the editor
tsbox sdk ls | info <sdk> | add <path|git+url#ref> | rm <name> | init <name> [--provider deno|go] | test <path>
tsbox version
```

**Daemon:** All box commands (including `run` in the foreground) talk to tsboxd; `check`, `types` and `sdk` work
locally. The CLI tries `TSBOX_HOST`, on Linux `/run/tsbox/tsboxd.sock` (system daemon), and then the user
daemon. `tsbox setup` makes tsboxd permanent: systemd unit on Linux, `HKCU\...\Run\tsboxd` (`tsbox daemon
start`, which starts it without a window and returns) on Windows, LaunchAgent `dev.tsbox.tsboxd` on macOS
(restarted only after a crash, so `daemon stop` stops it). If such a service is set up for the default state
but not reachable, the CLI reports how to start it and does not start a daemon of its own (Windows: it runs what
the logon entry runs, a permanent daemon of the same state). If no service is
set up and none answers, it starts `tsbox daemon --autostarted --idle 5m` detached (output to
`<state>/tsboxd.log`); it exits after 5 min without a running box and without a connection (`TSBOX_IDLE`).
`TSBOX_NO_AUTOSTART=1` turns this off. An autostarted daemon of a different build is replaced as long as no box
is running. Each box has its own driver (`BoxSpec.Driver`, `run --driver`, `"driver"` in `tsbox.json`); the engine loads a
driver when the first box needs it and retries a failed load after 30 s. There is no default driver: a box
without one is refused (`ErrNoDriver`), and the stored specification keeps the box's driver. A driver that cannot be loaded fails only the boxes that ask for it. Builds run with the box's
driver (build sandbox for gvisor/firecracker); isolating and other builds have separate slot limits. The rootfs is
the daemon's (`TSBOX_ROOTFS`). `GET /v1/info` lists all drivers as `drivers`; the CLI refuses a daemon older than
0.2 that has no such list. If an autostarted
daemon ends right away (e.g. `runsc` missing), the CLI shows its error at once instead of waiting.

| Address | Linux/macOS | Windows |
|---|---|---|
| User daemon | `<state>/run/tsboxd.sock` (directory 0700, socket 0600; for paths > 100 characters `$XDG_RUNTIME_DIR/tsbox/<hash>.sock` or `/tmp/tsbox-<uid>/`, owner checked) | named pipe `\\.\pipe\tsboxd-<hash(SID, state)>`, DACL `D:P(A;;GA;;;<SID>)`, the client checks the owner of the server process |
| System daemon | `/run/tsbox/tsboxd.sock`, directory 0750, socket 0660 `root:tsbox` | – |

**API (`/v1`, JSON, streams as NDJSON):** `GET info` · `GET boxes?all=` · `POST boxes` `{spec, start,
autoRemove, attach, env}` (with `attach` a stream of logs, events and the final status; if it breaks, the daemon
stops the box) · `GET|DELETE boxes/{name}` · `POST boxes/{name}/start|stop|restart` ·
`GET boxes/{name}/logs?follow&since&script&tail` · `GET stats?box&stream` · `GET events?since&box` ·
`PUT boxes/{name}` `{spec, env, grace}` (update: build and check first while the old box runs, then stop it and
start the new one if it was running; name, storage and logs stay) · `POST boxes/{name}/emit` `{sdk, event,
script, payload}` (default `inbox`/`message`; answer `{delivered}`) · `POST boxes/{name}/health?script`
(health check now; answer `[{script, result: ok|fail|none|not_running, message, tookMs, health}]`, waits at
most the checks' timeouts) · `GET metrics` (Prometheus text) ·
`GET tenants` · `POST shutdown`. Errors: `{"error":{"code","message"}}` with `not_found`, `conflict`, `invalid`,
`build`, `quota`, `not_running`, `timeout`.

**Metrics:** `GET /v1/metrics` on the socket, and with `--metrics-addr` (`TSBOX_METRICS_ADDR`) `GET /metrics` on
a TCP address that serves nothing else. It contains box and script names, states, limits, measurements, restarts,
SDK calls by result (`tsbox_sdk_calls_total{box,sdk,method,code}`) and tenant sums, never specifications or
secrets. Bind it to loopback or a monitoring network: box names may be sensitive.

**Tenant quotas:** `--tenant-label` names a label (e.g. `tenant`), `--tenant-quota` the quota every tenant gets.
`boxes` counts all boxes of the tenant (also stopped ones, also those the daemon has not loaded since its start);
`memory`, `cpu` and `pids` add up the box limits of running boxes and are checked at every start and update.
Labels are set with `tsbox run --label key=value` (keys `tsbox.*` are reserved). Boxes without the label have no quota. The error code is `quota` (HTTP 409).

**State:** `<state>/boxes/<name>/tsboxd.json` (specification with the scripts' build contexts and references
`file:`/`env:`, desired state, last status), `contexts/<sha256>/` (uploaded build contexts), `artifacts/`,
`logs/<script>.log` + `.log.1` (JSON lines, rotation at 10 MiB). At start tsboxd loads all boxes; it restarts
those with desired state "running" and a restart policy ≠ `no` (build from the uploaded contexts; specifications
without one, from before 0.9.0, by path). The CLI sends `env:` secrets along as values; tsboxd keeps them in memory only.
After a restart of the daemon, `tsbox start` passes them again.

**Project file `tsbox.json`** (strict, paths relative to the file, boxes are named `<project>-<box>`):

```json
{
  "name": "demo",
  "boxes": {
    "bot": {
      "limits": {
        "memory": "256Mi",
        "cpu": 0.5,
        "startCpu": 2,
        "pids": 64
      },
      "restart": "on-failure:5",
      "storage": "bot",
      "profile": "default",
      "driver": "gvisor",
      "labels": {
        "team": "a"
      },
      "sdks": {
        "kv": {},
        "http": {
          "grants": {
            "host": ["api.github.com"]
          },
          "config": {
            "token": "env:GITHUB_TOKEN"
          }
        },
        "own": {
          "path": "./sdks/own"
        }
      },
      "scripts": {
        "main": {
          "entry": "src/bot.ts",
          "params": {
            "x": 1
          },
          "limits": {
            "heap": "64Mi",
            "rss": "96Mi",
            "threads": 32,
            "timeout": "0",
            "watchdog": "10s"
          },
          "health": {
            "interval": "30s",
            "timeout": "5s",
            "retries": 3,
            "startPeriod": "0",
            "onUnhealthy": "restart"
          }
        },
        "cron": {
          "entry": "src/cron.ts",
          "restart": "always"
        }
      }
    }
  }
}
```

`up` creates missing boxes, recreates changed ones (label `tsbox.spec-hash` over specification and sources) and
removes boxes that are no longer in the file. Without `-d` it follows the logs, Ctrl+C stops the boxes. `down`
removes all boxes of the project (kv data stays). The project name defaults to the directory name; the label
`tsbox.project-dir` records the directory, so `up` and `down` refuse to touch boxes of another directory with the
same project name (give one of them its own `"name"`).

**Exit codes of `run`:** the script's code; 137 for limits (`rss`, `threads`, `heap`, `oom`, `watchdog`,
`timeout`) and `unhealthy`; 126 for `integrity`/`protocol`; 125 for errors of tsbox or tsboxd (build, start); 2 for wrong input
(unknown command or flag, invalid value, missing script); 130 for Ctrl+C.

**Exit codes of the other commands:** 0 success; 1 failure (box not found, build failed in `check`, tsboxd not
reachable, ...); 2 wrong input; 130 for Ctrl+C in `logs -f`, `stats`, `events` and `up`.

## 4. Go API

```go
func main() {
	tsbox.Init() // the own binary serves as tsbox-init in the box
	e, _ := tsbox.New(ctx, tsbox.WithLogs(onLog), tsbox.WithEvents(onEvent),
		tsbox.WithProvider("mysdk", myProvider), tsbox.WithSDKDir("./sdks"))
	b, _ := e.Run(ctx, tsbox.BoxSpec{
		Name: "bot", Limits: tsbox.Limits{Memory: 256 << 20, CPU: 0.5},
		Restart: tsbox.RestartPolicy{Mode: tsbox.RestartOnFailure},
		SDKs: []tsbox.SDKUse{{Name: "kv"}, {Name: "http", Grants: map[string][]string{"host": {"api.github.com"}}}},
		Scripts: []tsbox.ScriptSpec{{Name: "main", Entry: "bot.ts", Limits: tsbox.ScriptLimits{RSS: 96 << 20}}},
	})
	st, _ := b.Wait(ctx) // or b.Stop(ctx, 5*time.Second), b.Status(), b.Stats(ctx)
	for l, err := range b.Logs(ctx, tsbox.LogOptions{Tail: 100, Follow: true}) { … } // from the log files
	_ = e.Remove(ctx, "bot", true)
}

// Against a running daemon:
c, _ := client.New(client.Hosts()[0])
boxes, _ := c.List(ctx, true)
for m, err := range c.Attach(ctx, client.CreateRequest{Spec: spec}) { … } // like tsbox run
```

- **Public packages:** `tsbox` (engine), `client` (API of tsboxd), `sdk` (provider API), `manifest` (manifest, grants), `kvstore` (storage interface of `@tsbox/kv`). Everything else is `internal/`.
- **Update:** `Engine.Update(ctx, spec, grace)` builds and checks the new specification while the old box keeps running (a build error changes nothing), then stops the old box and starts the new one if the old one ran; if the new one does not start, it starts the old specification again. Storage and log files stay.
- **Host → script:** `Box.Emit(sdk, event, payload, script)` delivers an event of an active SDK to the scripts that subscribed to it (never blocking, ≤ 256 KiB). The bundled SDK `inbox` is the generic channel; its method `send` becomes the engine event `script_message` (`Event.Detail` = topic, `Event.Payload` = data).
- **Quotas and counters:** `WithTenantQuotas(label, fn)`, `Engine.Tenants()`, `ParseQuota`; `Engine.SDKCalls()` counts finished SDK calls per box, SDK, method and result (`ok` or the error code; unknown SDKs as `_unknown`, unknown codes of external providers as `other`).
- **kv storage:** `WithKVStore(store)` replaces the default `kvstore.FileStore` (e.g. with PostgreSQL); a store provides atomic updates per key, versions, expiry and the quota.
- **Logs:** per script `<state>/boxes/<box>/logs/<script>.log`, rotated at 10 MiB (`WithLogFileSize`), at most two files; can be turned off with `WithoutLogFiles()`. A separate goroutine writes them via a bounded queue (losses are counted). Each script may log 20 lines/s (burst 100); lines above it are counted (`ScriptStatus.DroppedLogLines`, metric `tsbox_script_log_lines_dropped_total`) and reported by a line "tsbox: N log lines dropped" before the next line that passes and when the script ends. `LogLine.Seq` is strictly monotonic; `Box.Logs`/`Engine.Logs` return stored lines (`Since`, `Script`, `Tail`) and with `Follow` new ones until the box ends.
- **Script states:** `pending` (not started yet) → `starting` (process started, @tsbox/core not up yet) → `running` (the first frame of the script arrived: its first heartbeat, a log line, an SDK call, …; independent of whether and how it logs) → `ready` (only after the script's own `ready()`, opt-in) → `exited`; also `backoff` and `broken`. `script_started` is emitted once per start, `script_ready` at `ready()`.
- **Health checks:** `ScriptSpec.Health` (`HealthCheck{Interval, Timeout, Retries, StartPeriod, OnUnhealthy}`, defaults 30 s, 5 s, 3, 0, `none`) asks the script's `health()` handler (@tsbox/core) every interval with the frame `health_probe`. A check fails when the handler returns `false` or a text (the reason), throws, or does not answer within the timeout; after `Retries` failed checks in a row the script is `unhealthy` (event `script_unhealthy`, `Detail` = reason), one passed check makes it `healthy` again (`script_healthy`). Failures within `StartPeriod` after the start of a run do not count. With `OnUnhealthy: restart` the engine ends the script with the reason `unhealthy`, which counts as a failure (restart policy, backoff, circuit breaker). Without a configured check a script that registers a handler is checked with the defaults and only reported. `ScriptStatus.Health` (`state`: `starting`, `healthy`, `unhealthy`, `none` = configured, but no handler; `failingStreak`, `lastCheck`, `lastError`) is set while the run is checked; metrics `tsbox_script_healthy` and `tsbox_script_health_failing_streak`. `Box.CheckHealth(ctx, script)` (`tsbox health`) runs a check now and waits for the answer; it counts like a scheduled check, and an open probe is awaited instead of sending a second one. The watchdog stays separate: it catches a blocked event loop, the health check a script whose loop runs but that no longer does its work.
- **Events** (asynchronous, never blocking, losses are counted): `box_started`, `box_exited`, `box_quarantined`, `script_started`, `script_ready`, `script_exited` (with reason), `restart_scheduled`, `circuit_open`, `integrity_failed`, `oom`, `violation`,
`script_message` (@tsbox/inbox), `script_unhealthy`, `script_healthy`; tsboxd adds `box_created`, `box_removed`, `box_updated`.
- **Exit reasons:** `exit`, `crash`, `heap`, `rss`, `threads`, `oom`, `watchdog`, `timeout`, `integrity`, `protocol`, `backpressure`, `spawn_failed`, `killed`, `stopped`, `unhealthy`, `box_hung`, `box_died`, `box_shutdown`.
- **Restart policy:** `no` | `on-failure` | `always`, backoff 1 s · 2^(n−1) up to 60 s. Circuit breaker: n failures in 10 min ⇒ `broken`. `integrity` and `protocol` never restart; a hung or dead box is quarantined.
- **Profiles and host OOM:** `BoxSpec.Profile` selects the rootfs (gVisor only; `WithRootFS` = `default`, `WithProfilesDir` for others, `Engine.Profiles()` lists them with their fingerprint). `WithOOMScoreAdj` (default 500) applies to the host processes of every box.
- **Build cache and platform:** unchanged scripts are not rebuilt (key over script directory, SDK modules, core, bundler and its version; `WithoutBuildCache()` turns it off). Real builds of an engine are limited (dev 4, gVisor and Firecracker 2); store entries unused for 7 days are removed. `WithGVisorPlatform("kvm")` or `TSBOX_PLATFORM` selects the gVisor platform (needs `/dev/kvm`). Without it the driver uses systrap, or kvm if a test sandbox shows that only kvm works on this host.
- **CPU boost at start (opt-in):** `Limits.StartCPU` (`--start-cpu`, `"startCpu"`) lets the box start with more CPU until all scripts are ready or have ended (at most 30 s); after that `Limits.CPU` applies. If the reset fails, the box is ended. Works under gVisor (cgroup `cpu.max`) and dev on Windows (job object).

- **Gateway and exposed boxes:** `BoxSpec.Expose` (`tsbox run --expose`, `"expose"` in `tsbox.json`) makes a box reachable through the gateway (`Engine.GatewayHandler`, `tsbox daemon --gateway <addr>`) at `/<box>/` and activates `@tsbox/serve`. Scripts register endpoints with the method `endpoint` (`serve(handler)` = `""` = `/<box>/`, `serve("admin", …)` = `/<box>/admin/`; per run, `BoxStatus.Endpoints`). The gateway hands a request inside tsboxd to one script of the endpoint (round robin): event `request` with `endpoint`, the path without the prefix, `X-Forwarded-For/-Proto/-Host/-Prefix` set by the gateway (client values dropped). Responses lose `Set-Cookie` and get `Content-Security-Policy: sandbox` (one origin for all boxes); `Location: /…` keeps the prefix. No port is opened for a box. `Engine.Routes`, `GET /v1/routes`.

## 5. Protocol v2

`u32 big endian length | JSON object`, 1 byte up to 1 MiB. Unknown fields and types are rejected, IDs are ≤ 2⁵³−1.

| Type | Direction | Fields |
|---|---|---|
| hello | init → host | p{proto, init, uidMode, baselineRss} |
| start / stop | host → init | sid, p{artifact, sha256, uid, heapMiB, rssBytes, threads, timeoutMs, watchdogMs, params} |
| call / ret | script → host / back | id, sdk, m, p / id, p \| err{code, msg} |
| sub / unsub / event | script → host / host → script | sdk, events[] / sdk, name, p |
| ready, log, stats | script → host | – / level, msg / p{heapUsed, heapTotal, external} |
| alive | script → init (heartbeat); init forwards only the first one of every start (`starting` → `running`) | – |
| pstats, exit | init → host | p[{sid, rss, cpuNs, threads}] / sid, p{code, signal, reason, detail} |
| ping / pong | host ↔ init (box watchdog) | id |
| health_probe / health | host → script / script → host | sid, id / id, p{status: ok \| fail \| none, msg}; `health` without id: the script registered a handler |
| init, init_ok, open, opened, close, emit | engine ⇄ external provider | see §6.4 |

init always sets the `sid` from the pipe, the engine sets the box identity from the driver's channel.
`proto.FromScript` and `proto.FromInit` define which types a script or init may send.

## 6. SDKs

### 6.1 Layout

```
my-sdk/
  tsbox-sdk.json   manifest
  mod.ts           TS module (types + wrapper over @tsbox/core)
  example.ts       optional; "tsbox sdk test" runs it in a box
  provider/        only for an external provider
```

### 6.2 Manifest

```json
{
  "name": "http", "version": "0.1.0", "tsbox": "^0.1",
  "import": "@tsbox/http", "module": "mod.ts",
  "provider": { "builtin": "http" },
  "config": { "maxBody": { "type": "bytes", "default": "1Mi" }, "token": { "type": "secret" } },
  "permissions": { "host": { "type": "host-pattern", "multiple": true, "required": true } },
  "methods": { "fetch": { "permission": "host", "rate": "10/s", "burst": 20, "concurrency": 4,
                          "maxParams": "256Ki", "maxResult": "1020Ki", "timeout": "30s" } },
  "events": { "tick": {} }
}
```

- The provider is either `builtin` (registered in the engine) or `exec` (external process; `deno` stands for the host's Deno, `./x` is relative to the SDK).
- The prefix `@tsbox/` is reserved for bundled SDKs.
- Configuration types: `string`, `int`, `bool`, `bytes`, `duration`, `secret` (only `file:`/`env:`).
- Right types: `string`, `host-pattern`, `int`, `bytes`, `enum`.
- Core upper limits: parameters and result just below 1 MiB, timeout ≤ 5 min, ≤ 64 concurrent calls per method.

### 6.3 Checks before every call (core)

1. SDK active and method in the manifest; otherwise `not_found`, the same answer for both
2. right granted (`permission_denied`)
3. parameter size (`too_large`)
4. rate per script and method (`rate_limited`)
5. concurrency per method and at most 16 per script
6. time limit of the method
7. result size

The provider checks the content. The script sees foreign errors only as a neutral `internal`.

### 6.4 Provider protocol for external providers

One process per SDK and configuration, sessions via `sid`:

`init{proto,sdk,version,config}` → `init_ok` · `open{sid,box,script,grants}` → `opened` ·
`call{sid,id,m,p}` → `ret{sid,id,p|err}` · `emit{sid,name,p}` · `close{sid}` · `log` · `ping/pong`

If the process dies, open calls fail with `unavailable`; the next open restarts it.

### 6.5 Bundled

| SDK | Provider | Content |
|---|---|---|
| `log` | builtin | structured lines with fields |
| `kv` | builtin | get/set/delete/list/incr per storage and script, versions for compare-and-set (`ifVersion`), TTL, paged lists (`after`, `limit`), quota 1 MiB, value ≤ 64 KiB; storage behind `kvstore.Store` (default: snapshot `<state>/kv/<storage>/v2/<script>.json` plus a synced journal `<script>.log`, one line per change, compacted once larger than the snapshot; files of 0.3 are migrated) |
| `http` | builtin | fetch: host allowlist, https only, IP check while connecting (against SSRF and DNS rebinding), redirects checked, no proxy, no cookies, size and time limit |
| `echo` | external (Deno) | template for external providers with events |
| `inbox` | builtin | messages host ⇄ script: event `message` from `Box.Emit`/`tsbox emit`, method `send` → engine event `script_message` |
| `serve` | builtin | HTTP for exposed boxes through the gateway; methods `endpoint` `{name, remove}` and `respond` `{id, status 200–599, headers, body}`, event `request` `{id, endpoint, method, url, headers, body (base64), remote}` to one script of the endpoint (round robin); config `token` (secret, Bearer), `timeout` 30 s, `maxBody` 512 KiB, `rate` 50/s, `burst` 100, `concurrency` 16; metric `tsbox_gateway_requests_total{box,code}` |
| `cron` | builtin | right `schedule` (`[name=]expression`: 5 fields, `@daily`, `@every 30s` …, at most 32), config `timezone`; event `tick`, method `next`; checked when the box is created (`sdk.GrantValidator`) |

## 7. Security model

| # | Invariant | Enforcement | Evidence |
|---|---|---|---|
| I1 | Identity only from the channel | box = the driver's pipe, script = init's pipe; the `sid` in the frame is overwritten | E2E `TestIdentityAndStop`, fuzz |
| I2 | No secret in the box | config stays on the host, `start` frame without secrets, init environment empty; tsboxd stores only references (`file:`/`env:`), `env:` values in memory only | `TestSecretsNotPersisted` (state, inspect, logs, events), `TestCanaryInBoxMemory` (memory of all box processes incl. the sentry's memfd, with positive control) ✅ |
| I3 | Box without network and without ports (the gateway of tsboxd hands requests to it as frames) | `runsc --network=none`; Deno without `--allow-net` | `TestSiblingsAndNetwork` (TCP, UDP, DNS with a native process) ✅ |
| I4 | Script only with its own artifact; no env/write/run/ffi/sys/net | runtime without file, network and process APIs (deno: flags), empty environment, own UID | `TestEscape` (incl. `node:`, dynamic imports, workers) ✅ |
| I5 | Bytes from the box do not crash the host | strict codec, `recover` for providers; sizes without NaN/Inf | 21 fuzz targets for all parsers (`scripts/fuzz.sh`, CI) ✅ |
| I6 | DoS stays in the box or script | cgroup (no swap, cpu, pids), the kernel OOM hits the largest script, box watchdog with `cgroup.kill`; per script heap, RSS, threads (RLIMIT_NPROC), run time, watchdog; every queue bounded; host OOM hits boxes first (`oom_score_adj` 500, tsboxd −500) | `TestLimits`, `TestThreads`, `TestBoxOOM`, `TestOOMScoreAdj`, `TestLoadManyBoxes` ✅ |
| I7 | SDK calls only within the grants | core + provider, default: deny | `TestSDK*`, provider unit tests ✅ |
| I8 | No writable path in the box | ro rootfs without overlay, `/tmp` empty and ro, no rw mounts | `TestProfile`, `TestSiblingsAndNetwork` ✅ |
| I9 | Only checked artifacts run | content-addressed, init checks SHA-256 before every start | `TestIntegrity` ✅ |
| I10 | Build without network and without host write access | build sandbox (gVisor) or `--no-remote --no-npm` (dev) | `TestBuildSandbox`, build unit tests ✅ |
| I11 | Scripts of one box cannot reach each other | own UID, no ptrace/kill; `cmdline`/`status` stay readable (gVisor ignores `hidepid`) | `TestSiblingsAndNetwork` ✅ |
| I12 | Only authorized users control tsboxd | socket 0600 (user) or 0660 `root:tsbox` (system), directories 0700/0750 with owner check; Windows: named pipe with a DACL for the user only, the client checks the owner of the pipe server | `TestAutostartIdleAndPerms` ✅ |

**Residual risks:**
- The dev driver does not isolate.
- With `StartCPU` (opt-in) a box may use up to 30 s more CPU than `CPU` at every start; restarts of single scripts trigger no boost, and only the operator starts a box (CLI, API or the restore by tsboxd).
- External providers are trusted code.
- Bugs in gVisor or the kernel; side channels between boxes.
- A compromised init can impersonate scripts of the same box (the box is the trust domain).
- The per-script RSS limit is only approximate under gVisor (`VmRSS − baseline`, spike finding 1). init measures the baseline (VmRSS of the idle runtime, about 1 s) only at the first start of a rootfs and init binary; the engine keeps the value in `<state>/baseline-rss.json` and passes it to later starts. An idle script therefore reports 0 RSS.
- Access to tsboxd corresponds to the `docker` group: whoever reaches the socket starts boxes with the daemon's rights. The system daemon runs as the user `tsbox` without capabilities ([rootless-daemon.md](rootless-daemon.md)): the CLI uploads every script's directory (content-addressed build contexts), and only `file:` secrets are read by path, with that user's rights.
- Installed SDKs live in the daemon's state; a user's `tsbox sdk add` does not affect the system daemon.

## 8. Platforms

| | Linux + gVisor | Linux + Firecracker (opt-in) | Linux without gVisor | Windows | macOS |
|---|---|---|---|---|---|
| usable drivers | gvisor, dev | firecracker, dev | dev + warning | dev + warning | dev + warning |
| box RAM | cgroup | cgroup in the guest (VM RAM = limit + 64 MiB) | watchdog | job object + watchdog (private memory without the unused writable sections of init's image) | – |
| box CPU / processes | cgroup | host cgroup of the VM / cgroup in the guest | – | job object | – |
| script RSS / threads | `VmRSS−baseline` / RLIMIT_NPROC | RssAnon (exact) / RLIMIT_NPROC (real guest kernel) | RssAnon / measured | private memory / – | – |
| UID per script | yes | yes, `/proc` with `hidepid=2` | no | no | no |
| host OOM hits boxes first | all box processes `oom_score_adj` 500 | the firecracker process 500 | init and scripts 500 | – | – |
| build | build sandbox | build microVM | host | host | host |

With `TSBOX_REQUIRE_ISOLATION=1` or `WithRequireIsolation()` tsbox refuses the dev driver. Deno (needed only for the runtime `deno`, Deno SDK providers and the dev driver
without `TSBOX_RUNTIME_SPEC`) is found via
`TSBOX_DENO`, `PATH` or the npm installation on Windows; the npm wrapper is skipped.

## 9. Project structure

```
tsbox.go engine.go box.go sdkcall.go logs.go   engine (public)
client/  sdk/  manifest/               API client, provider API, manifest (public)
cmd/tsbox/                             CLI (+ roles daemon, __init, __exec, __oomexec, __probe, __fcinit, __fcexec), CLI E2E tests
internal/daemon                        tsboxd: API, state, socket/pipe
internal/logfile  internal/project    log files with rotation, tsbox.json
internal/profile  internal/fsutil     named profiles (rootfs), file helpers: rename and RemoveAll with retries and fallbacks (Windows), SHA-256, path checks
internal/proto                         frames v2
internal/initbox                       tsbox-init
internal/driver/{gvisor,firecracker,dev,cgroup}   drivers, build sandbox / build microVM
internal/fcguest  internal/fcproto     PID 1 in the Firecracker microVM, vsock protocol
internal/build                         bundler, artifact store, build cache
internal/sdkreg                        registry, lock.json
internal/providers/{log,kv,httpp,cron,extproc}  (inbox: emit.go)
kvstore/                               storage interface of @tsbox/kv, FileStore
internal/denobin  internal/sdktest
js/core/                               @tsbox/core
sdks/{log,kv,http,echo,inbox,cron}/   bundled SDKs (embedded)
examples/  testdata/{scripts,attack,sdk,sdk-secret}/
scripts/                               build-rootfs.sh (embedded for setup, PROFILE=), wsl-test.sh (also CI), fuzz.sh
docs/
```

## 10. Planned

- a public driver API (own isolation drivers outside this repository)
- an SDK index (finding and installing SDKs by name)
