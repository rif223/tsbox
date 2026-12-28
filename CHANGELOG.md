# Changelog

All notable changes to tsbox. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/);
versions are the tags `v<version>` (see CONTRIBUTING.md, Releases).

## [Unreleased]

## [0.11.0] - 2026-12-28

### Added

- **Deleting kv data:** `tsbox rm --data <box>` removes a box with the data of its storage area. Without the flag the
  data stays, as before. API: `DELETE /v1/kv/{storage}`, refused with `in_use` while a box uses the area, also a
  stopped one; Go: `Engine.DeleteKV`, `client.DeleteKV`. Own kv stores support it with the optional interface
  `kvstore.Deleter` (`FileStore` does); without it the answer is `not_supported`.

### Fixed

- `tsbox setup` also named boxes without a restart policy as "do not run yet", although tsboxd never starts them on
  its own.
- Several `tsbox` processes started at once failed, or left an incomplete bundled SDK behind, when the bundled SDKs
  were not unpacked in the state directory yet (`…/sdks/builtin/….tmp/mod.ts: no such file or directory`).

## [0.10.1] - 2026-12-27

### Upgrading

- **System installations from before 0.9.0** (tsboxd as root): after `sudo tsbox setup --force`, tsboxd runs as the
  user `tsbox` and cannot read scripts in home directories, so boxes created by 0.8 or older do not start again on
  their own. Setup names them now; `tsbox start <box> …`, as the user who owns the scripts, uploads the scripts
  and starts the boxes. Without the gap: replace the binary, `sudo systemctl restart tsboxd`, `tsbox update <box>` for
  every box, and only then `sudo tsbox setup --force`.

### Fixed

- `tsbox up` said "up to date" for a running box of 0.8 or older and left its scripts to be read by path. It uploads
  them now.

## [0.10.0] - 2026-12-27

### Upgrading

- **Existing images keep working:** an image without `/etc/tsbox/runtime.json` (every image of earlier
  releases) runs all boxes with Deno, as before. To get the built-in runtimes, rebuild it:
  `make runtimes rootfs`, or unpack the release archive `tsbox-runtimes_0.10.0_linux_amd64.tar.gz` to
  `/usr/local/lib/tsbox/runtimes` ([installation](https://github.com/rif223/tsbox/blob/main/website/guide/installation.md#prebuilt-binaries)) and run
  `sudo tsbox setup --force --runtimes /usr/local/lib/tsbox/runtimes` (with `--deno` to keep the runtime `deno`).
  tsboxd is stopped meanwhile and restores its boxes afterwards.
- **Deno users:** scripts that only use `@tsbox/core`, SDKs and web APIs run unchanged on `v8`. Scripts that use
  `Deno.*`, npm/jsr or remote imports need `--runtime deno`, which the daemon must allow:
  `tsbox daemon --allow-runtime v8,quickjs,deno`. See [docs/runtimes.md](https://github.com/rif223/tsbox/blob/main/docs/runtimes.md#moving-from-deno).
- `v8`/`quickjs` boxes are bundled with esbuild and type-checked with TypeScript 7 against the globals of their
  runtime: `Deno.*`, and `fetch` without an SDK, are type errors there. Images need the type checker
  (`/opt/tsbox/typescript`, part of the runtimes): rebuild them with the runtimes of this release. The build
  cache is rebuilt once.

### Added

- **Built-in JavaScript runtimes** ([docs/runtimes.md](https://github.com/rif223/tsbox/blob/main/docs/runtimes.md)): `v8` (V8 15.8 jitless with the
  V8 sandbox, the default of new images) and `quickjs` (QuickJS-ng 0.18 in wasmtime 51, AOT-compiled). Sources
  and reproducible builds live in `runtimes/` (pinned tags, commits and checksums in
  `runtimes/versions.env`; `make runtimes`).
- **Runtime choice per box:** `tsbox run --runtime`, `"runtime"` in `tsbox.json`; the operator allows runtimes
  with `tsbox daemon --allow-runtime`/`--default-runtime`, per tenant with `--tenant-runtime`. `tsbox doctor`,
  `ps` and `inspect` show them; an error caused by a feature a runtime lacks (e.g. `Intl` in quickjs) gets a hint.
- **Bundling without Deno:** esbuild as a Go library (`tsbox __bundle` in the build sandbox): file, JSON and
  SDK imports, dynamic `import()` with fixed paths and patterns; npm, jsr, node and remote imports are refused.
- **Type check of `v8`/`quickjs` boxes** with tsc of TypeScript 7.1.2 (pinned with its checksum, in the build
  sandbox), strict as `deno bundle --check` was, against declarations of exactly the globals the runtime has
  (`runtimes/types`): a script that uses `Deno.*`, `fetch` without an SDK or `indexedDB` fails the build instead
  of at run time.
- **Prebuilt runtimes for CI and releases:** `.github/workflows/runtimes.yml` builds and publishes them as
  release `runtimes-<n>`; `scripts/fetch-runtimes.sh` downloads the archive pinned in `runtimes/prebuilt.env`
  and checks that it was built from the `runtimes/` of the checkout.
- **Triggers in the style of Workers** ([docs/triggers.md](https://github.com/rif223/tsbox/blob/main/docs/triggers.md)): `export default { fetch,
  scheduled, queue }`, routing by host and path, scale to zero (`idleTimeout`), cron schedules without overlap,
  durable queues with retries, backoff and dead letters; per-box and per-tenant limits.
- **WebSockets** ([docs/websockets.md](https://github.com/rif223/tsbox/blob/main/docs/websockets.md)): `WebSocketPair`, `accept()`,
  `Response(null, {status: 101, webSocket})`, through the gateway as frames; limits per box, client address and
  tenant, message size, rate, idle timeout, ping/pong, origin check against cross-site WebSocket hijacking.
- **Snapshot starts for Firecracker** (opt-in, [docs/snapshots.md](https://github.com/rif223/tsbox/blob/main/docs/snapshots.md)):
  `tsbox daemon --snapshot-start firecracker` restores microVMs from a snapshot of a prewarmed, empty box
  (start 1.2 s → 0.5 s, RAM per idle box 81 → 22 MiB), with fresh entropy per restore and verified, root-only
  snapshot files. Not offered for gVisor, where a restore was barely faster than a cold start.
- `make` targets (`tsbox`, `runtimes`, `rootfs`, `test`, `check`); `scripts/release.sh` adds the runtime archive.

### Changed

- Deno is optional: tsboxd starts without it; it is needed only for the runtime `deno`, Deno-based SDK
  providers and the dev driver without `TSBOX_RUNTIME_SPEC`. `scripts/build-rootfs.sh` installs the runtimes
  (`RUNTIMES`, checked against `SHA256SUMS`) and Deno only with `DENO=…`; `tsbox setup` got `--runtimes` and
  `--deno`, and rebuilds an existing image with `--force` and one of them. A profile is an image with a runtime list or Deno.

### Fixed

- `v8`: handles created by the event loop lived in its outermost handle scope until the process ended, and with
  them every stdin chunk: about 1.7 MiB/min more memory outside the JS heap under 100 timer ticks/s (≈1 MiB/h
  for a typical script). Every loop turn and every call into JavaScript now has its own handle scope.
- Firecracker: the rootfs image had an entry named `/dev/console` in its root directory (debugfs takes the
  name literally), so every `readdir("/")` in the guest failed with EIO. Images are rebuilt once (layout
  version 2) and checked with `e2fsck` after building; `e2fsck` is now required next to `mkfs.ext4` and
  `debugfs`.
- `tsbox setup --force --runtimes <dir>` kept an existing image, although the docs said that it rebuilds it.
- gVisor and Firecracker accept an image without Deno when it has a runtime list, also `tsbox setup` when it
  prepares an existing image for tsboxd without root.
- gVisor: the first builds of a daemon run in parallel and all wrote the copy of the tsbox binary for the build
  sandbox through the same temporary file. A build could fail with `rename …/tsbox.tmp …: no such file or
  directory` or start an incomplete binary. One build writes it now, the others wait.
- The build cache of the dev driver never hit when the state directory was behind a symbolic link (macOS) or a
  short name (Windows).
- The artifact store and the copies of artifacts in box directories are written crash-safe (temporary file,
  fsync, rename, fsync of the directory). A store entry left empty or partial by a power loss is no longer
  handed out (it made the box fail its integrity check) but replaced; a damaged entry is never copied.
- A daemon restart could fail to restore a box with `open …/artifacts/sha256/<hash>.js: no such file or
  directory`. All boxes are restored at once, and the cleanup of the artifact store after the first build
  removed a store entry (unused for 7 days) that another box had just got from the build cache and was about
  to copy. The cleanup now waits for running builds.
- A script with many SDK calls in flight (e.g. 400 parallel `queue.send` that the host rate-limits) could be
  ended with "backpressure: script does not read its messages": the queue towards the script also had a
  limit of 256 frames. Only its byte limit (4 MiB) counts now.

## [0.9.0] - 2026-12-09

### Upgrading

- Existing system installations run `sudo tsbox setup --force` once: it creates the user `tsbox`, its
  subordinate IDs and the AppArmor profile, and hands `/var/lib/tsbox` over (details below).
- Firecracker boxes of the system daemon need `newuidmap`/`newgidmap`: `sudo apt install uidmap`.
- Upgrade the CLI together with the daemon: a 0.8 CLI sends scripts by path, which a 0.9 system daemon refuses
  (scripts are uploaded now).

### Security

- **tsboxd runs without root** ([docs/rootless-daemon.md](https://github.com/rif223/tsbox/blob/main/docs/rootless-daemon.md)): the systemd unit of
  `tsbox setup` runs `tsbox daemon --system` as the system user `tsbox` with no capabilities. gVisor runs as
  `runsc --rootless`, so sentry and gofer are no longer host UID 0. Every Firecracker VMM runs in a jail of
  user, mount, PID, IPC, UTS and network namespaces (`tsbox __fcjail`) with its own UID/GID from tsbox's
  subordinate IDs (63000-63999, `newuidmap`, package `uidmap`). That is the jailer's chroot and per-VM UID
  without root. Boxes get cgroups below the service's own (`Delegate=yes`). The unit adds
  `ProtectSystem=strict`, `ProtectHome=read-only`, `ProtectProc=invisible`, `DevicePolicy=closed`, a syscall
  deny list and a capability allow list; `systemd-analyze security` rates it 4.8 instead of 7.0. As root
  (library, tests, a unit started by hand), everything works as before.

### Changed

- **Scripts are uploaded instead of read by path.** The CLI packs a script's directory with its user's rights
  and uploads it content-addressed (`HEAD`/`PUT /v1/contexts/<sha256>`, `ScriptSpec.Context`); tsboxd builds
  from that snapshot, also on restarts after a reboot, so edited files take effect with the next
  `tsbox run`/`up`. The system daemon refuses specifications it would have to read by path. Only `file:`
  secrets are still read by path, with the rights of the user `tsbox` (`setfacl -m u:tsbox:r <file>`).
- `tsbox setup --force` moves an existing root installation over: it creates the user, its subordinate IDs
  and, on Ubuntu ≥ 23.10, an AppArmor profile for user namespaces. It hands `/var/lib/tsbox` to tsbox (rootfs
  and profiles stay root's) and removes the files only root may read from the rootfs (shadow, locks,
  ldconfig cache). `build-rootfs.sh` does the same for new rootfs directories.

## [0.8.3] - 2026-12-09

### Fixed

- **`tsbox setup --firecracker` on arm64:** Firecracker boots the arm64 `Image` format on aarch64, but setup
  only accepted ELF kernels and failed with "not an ELF image" on every arm64 host. The check now follows the
  architecture.

### Security

- **Own reproducible guest kernel on arm64 too** (#9): the aarch64 kernel also comes from the release
  `guest-kernel-6.1.155` (built twice on a native arm64 runner, identical, build provenance attestation) and is
  pinned by SHA-256. tsbox no longer depends on Firecracker's CI bucket on either architecture. The kernel
  workflow now also checks every build against the kernel already published for its architecture and never
  replaces a published file.

## [0.8.2] - 2026-12-09

### Security

- **Own reproducible guest kernel** (#9): on x86_64, `tsbox setup --firecracker` installs the kernel of the
  release `guest-kernel-6.1.155` instead of the one from Firecracker's CI bucket. It is built by
  `scripts/build-kernel.sh` from a pinned Linux source and Firecracker's pinned CI configuration; the kernel
  workflow builds it twice and publishes it only if both builds are identical, with a build provenance
  attestation (`gh attestation verify vmlinux-6.1.155-x86_64 -R rif223/tsbox`). tsbox pins its SHA-256. arm64
  keeps the pinned kernel of Firecracker's CI.
- **Signed release attestations and SBOM** (#9): every release archive gets a build provenance attestation and
  an SBOM attestation; the SPDX SBOM `tsbox.spdx.json` is part of the release. Verify an archive with
  `gh attestation verify <archive> -R rif223/tsbox`.

### Added

- `scripts/test-systemd-unit.sh` checks the hardened systemd unit on a real host (#8): runs tsboxd under
  systemd, starts a box with every isolating driver that is set up and checks that the dev driver is refused.

## [0.8.1] - 2026-12-08

### Fixed

- **Firecracker with the jailer:** concurrent builds and box starts copied the guest kernel to the same
  temporary file, so one of them failed with `rename …vmlinux.tmp …: no such file or directory`. Since 0.8.0
  uses the jailer by default, this hit every host with the jailer installed. Each copy now has its own
  temporary file.

### Security

- **Host builds get a minimal environment** (#12): `deno bundle`/`deno info` of host builds (dev driver) no
  longer inherit the daemon's environment, only `PATH`, `HOME`, `DENO_DIR`, the cache and temporary
  directories.
- **Hardened systemd unit** (#8): `tsbox setup` writes `NoNewPrivileges`, `ProtectSystem=full`,
  `ProtectKernelModules`, `ProtectKernelLogs`, `ProtectClock`, `RestrictRealtime` and `RestrictSUIDSGID`.
  Existing units are replaced with `tsbox setup --force`.
- **Pinned Firecracker downloads** (#9): `tsbox setup --firecracker` installs Firecracker v1.18.0 and the
  6.1.155 guest kernel and checks both against SHA-256 values built into tsbox. `TSBOX_FC_VERSION=latest` (or a
  tag) installs another release, checked only against its own hash file.

### Documentation

- The threat model names attackers and assets, the Firecracker and gateway zones and the configurations meant
  for untrusted code (#13).

## [0.8.0] - 2026-12-08

### Security

- **The system daemon refuses the dev driver** ([GHSA-r9pf-mj3x-j9hm](https://github.com/rif223/tsbox/security/advisories/GHSA-r9pf-mj3x-j9hm)):
  under `tsbox daemon --system` (root) a box with `"driver": "dev"` ran its scripts as root on the host, with
  Deno's permissions as the only boundary. Such boxes are now refused; `--allow-dev-driver` allows them again
  and logs a warning.
- **Firecracker runs every VMM under the jailer by default** (same advisory): when `jailer` is on the `PATH`
  (`tsbox setup --firecracker` installs it), tsbox uses it (chroot, own UID per VM). `TSBOX_FC_JAILER=0` /
  `--fc-jailer 0` turns it off; without the jailer, the driver note and `tsbox doctor` warn that the VMMs run as
  root.
- **The gateway keeps credentials from boxes** ([GHSA-r44x-h42j-x3hv](https://github.com/rif223/tsbox/security/advisories/GHSA-r44x-h42j-x3hv)):
  `Cookie` is never forwarded to a box, and `Authorization` is dropped when it carried the serve token.
- **No open redirects through the gateway** (#11): `Location` headers of a box are kept only for same-origin
  targets (paths, relative references, absolute URLs to the gateway's own host); other hosts,
  protocol-relative and backslash variants are dropped. tsboxd warns when the gateway listens beyond loopback.
- **Bounded stats channel** (#10): a Firecracker guest's stats answer may be at most 4 KiB; a longer line ends
  the VM instead of growing the daemon's memory.

### Changed

- `TSBOX_FC_JAILER` / `--fc-jailer` accept `0` (without jailer); the default is the jailer from `PATH` if
  present instead of none.

## [0.7.0] - 2026-11-29

### Added

- **Gateway and exposed boxes, without any ports:** `tsbox daemon --gateway 0.0.0.0:8080` (`TSBOX_GATEWAY`) is
  the one address for incoming HTTP. A box made reachable with `tsbox run --expose` (`"expose": true` in
  `tsbox.json`, `BoxSpec.Expose`; it activates `@tsbox/serve`) answers at `http://<host>:8080/<box>/`. Box names
  are unique per daemon, so the path is too. Its scripts register endpoints: `serve(handler)` is `/<box>/`,
  `serve("admin", handler)` is `/<box>/admin/` (several scripts with the same endpoint take requests in turn).
  The gateway hands each request to the box inside tsboxd: the box keeps no network and gets no port. The
  handler sees the path without the prefix, which comes as `X-Forwarded-Prefix` (and `info.prefix`);
  redirects to absolute paths keep it; `/<box>` redirects to `/<box>/`. The client address in
  `X-Forwarded-For` is the gateway's view and cannot be faked. All boxes share the gateway's origin, so
  responses lose `Set-Cookie` and get `Content-Security-Policy: sandbox`. Not exposed or unknown boxes answer
  404, stopped ones and boxes without a script for the endpoint 503, WebSocket upgrades 501. The limits and the
  token of `serve` apply as before.
- `GET /v1/routes` lists the gateway and the exposed boxes (also stopped ones) with their path and endpoints;
  `/v1/info` reports the gateway; `BoxStatus.Expose` and `BoxStatus.Endpoints`; `tsbox ps` has a `ROUTE`
  column; metric `tsbox_gateway_requests_total{box,code}`. Go: `Engine.GatewayHandler`, `Engine.Routes`,
  `Engine.GatewayCounts`, `client.Routes`.

### Removed

- **Ports of boxes (0.6.0):** `tsbox run -p`, `"ports"` in `tsbox.json`, `BoxSpec.Ports`/`BoxStatus.Ports`,
  `PortSpec`, `ParsePort`, `ParsePortRange`, `WithPorts`, `Engine.Ports`, `ErrPortConflict`,
  `tsbox daemon --ports`/`--port-bind` (`TSBOX_PORTS`, `TSBOX_PORT_BIND`), `sdk.PortHandler`/`sdk.Port`, and
  `Engine.ServeCounts` with the metric `tsbox_serve_requests_total` (now `tsbox_gateway_requests_total`).
  Boxes no longer open ports on the host: replace `-p 8101:serve` by `--expose` and reach the box through the
  gateway at `/<box>/`.

## [0.6.0] - 2026-11-29

### Added

- **Ports for boxes, like `docker run -p`:** `tsbox run -p 8101:serve bot.ts` (repeatable), `"ports":
  ["8101:serve"]` in `tsbox.json` or `BoxSpec.Ports`. `auto:serve` takes the next free port of the allowed
  range when the box is created and keeps it across updates. The operator allows ports with
  `tsbox daemon --ports 8100-8199` (`TSBOX_PORTS`; off without it) on `--port-bind` (`TSBOX_PORT_BIND`, default
  `127.0.0.1`). tsboxd listens while the box runs (a port taken by another program fails the start; the
  listener closes when the box ends) and hands the connections to the SDK named after the colon, which the port
  activates for the box. The box itself still has no network. A port belongs to one box (`ErrPortConflict`,
  HTTP 409 `conflict`); `tsbox ps` has a `PORTS` column, `BoxStatus.Ports` and `Engine.Ports` list them.
- **Ports are not tied to `serve`:** any provider that implements the new optional interface
  `sdk.PortHandler` (`ServePort(ctx, sdk.Port)`: listener, box, configuration, `Emit` to one subscribed
  script) can take ports, e.g. an SDK for plain TCP. The engine limits a port to 256 open connections; the SDK
  bounds what a connection may cost. External (process) providers cannot take ports yet.
  Go: `WithPorts`, `ParsePort`, `ParsePortRange`, `PortSpec`, `PortRoute`.

### Changed

- **@tsbox/serve speaks HTTP on the ports of its box** (`-p 8101:serve`) instead of on a shared listener with
  host or path routes. Limits, token, header filtering and the event/`respond` protocol are unchanged; scripts
  keep calling `serve(handler)`.

### Removed

- The routes of 0.5.0: `--grant serve:host=…` and `--grant serve:path=…`, `tsbox daemon --serve-addr` and
  `--serve-domain` (`TSBOX_SERVE_ADDR`, `TSBOX_SERVE_DOMAIN`), `Engine.HTTPHandler`, `ServeOptions`,
  `Engine.ServeRoutes`/`ServeRoute` (now `Engine.Ports`/`PortRoute`) and `ErrRouteConflict` (now
  `ErrPortConflict`). Host names, paths and TLS belong to a reverse proxy in front, e.g. Caddy:
  `bot.example.com { reverse_proxy 127.0.0.1:8101 }`.

## [0.5.0] - 2026-11-28

### Added

- **Health checks:** a script registers `health(() => …)` from `@tsbox/core` (nothing or `true` = healthy;
  `false`, a text with the reason or an exception = failed). tsbox asks it every `interval` (default 30 s); a
  check without an answer within `timeout` (5 s) fails as well, and after `retries` (3) failed checks in a row
  the script is `unhealthy`; one passed check makes it healthy again, failures within `startPeriod` after the
  start do not count. With `onUnhealthy: restart` the script is ended with the new exit reason `unhealthy`
  (a failure: restart policy, backoff and circuit breaker apply; `tsbox run` exits with 137). Configured with
  `ScriptSpec.Health` (`HealthCheck`), `"health"` per script in `tsbox.json` and `tsbox run --health-interval
  --health-timeout --health-retries --health-start-period --on-unhealthy`; a handler without a configuration is
  checked with the defaults and only reported. Visible as `ScriptStatus.Health`, in `tsbox ps` (e.g.
  `running (unhealthy)`), as the events `script_unhealthy` / `script_healthy` and the metrics
  `tsbox_script_healthy` and `tsbox_script_health_failing_streak`. Protocol: the frames `health_probe` and
  `health`.
- **@tsbox/serve, incoming HTTP without network in the box:** `tsbox daemon --serve-addr 127.0.0.1:8080
  --serve-domain boxes.localhost` (opt-in, own listener) forwards requests on the route the operator granted
  (`--grant serve:host=bot` → `bot.boxes.localhost`, or `--grant serve:path=/hooks/bot`) to a script that called
  `serve(handler)` (standard `Request` and `Response`; several scripts in turn). Limits per box from the SDK
  configuration: body 512 KiB, answer within 30 s, 50 requests/s (burst 100), 16 at a time, optional Bearer
  `token`. Hop-by-hop and `X-Forwarded-*` headers are replaced by tsboxd; path routes lose `Set-Cookie` and get
  `Content-Security-Policy: sandbox`. Routes are unique per engine (`ErrRouteConflict`, HTTP 409 `conflict`).
  Go: `Engine.HTTPHandler`, `Engine.ServeRoutes`, `Engine.ServeCounts`; metric `tsbox_serve_requests_total`.
  No TLS, WebSockets or streaming yet.
- **`tsbox health [--script name] [--json] <box>`** runs the health checks of a running box at once and shows
  result, time to answer, health and reason per script; exit code 0 only if every script passed. The check
  counts like a scheduled one. API: `POST /v1/boxes/{name}/health?script=`, Go: `Box.CheckHealth`,
  `client.CheckHealth`.

## [0.4.1] - 2026-11-28

### Added

- **Reading kv data as an operator:** `GET /v1/kv` lists the storage areas and scripts that hold data (keys, bytes,
  last change), `GET /v1/kv/{storage}/{script}?after=&limit=` returns their entries page by page (value, version,
  expiry; at most 500 per page). Read-only, on the socket like the rest of the API, so tools such as a web UI no
  longer need file access to `<state>/kv` (root only under `tsbox setup`). Go: `Engine.KVNamespaces`,
  `Engine.KVEntries`, `client.KVNamespaces`, `client.KVEntries`. Stores of `WithKVStore` can implement the new
  optional interface `kvstore.Lister` for the list (`FileStore` does); without it the list answers `not_supported`.

## [0.4.0] - 2026-11-28

### Added

- **@tsbox/kv v2:** versions per key with compare-and-set (`set(key, value, { ifVersion })`,
  `delete(key, { ifVersion })`, `getEntry`), atomic counters (`incr`), expiry (`ttl` in milliseconds) and paged
  listing (`listPage` with `after`/`limit`, `keys()` as an async generator).
- **Pluggable kv storage:** the public interface `kvstore.Store` and the option `tsbox.WithKVStore`, e.g. for a
  store in PostgreSQL. The default stays `kvstore.FileStore` below `<state>/kv`.
- **@tsbox/inbox:** messages between host and script. The host sends with `tsbox emit <box> <topic> [json]`,
  `POST /v1/boxes/{name}/emit` or `Box.Emit`; the script answers with `inbox.send`, which becomes the engine event
  `script_message` (`tsbox events`, `WithEvents`). `tsbox emit --event <sdk>:<event>` sends a raw event of any SDK.
- **@tsbox/cron:** schedules granted by the operator (`--grant 'cron:schedule=nightly=0 3 * * *'`) become `tick`
  events: 5-field expressions with lists, ranges, steps and names, the macros `@hourly` … `@yearly` and
  `@every <duration>` (at least 1s), time zone from the SDK configuration (default UTC). Invalid schedules are
  refused when the box is created (new optional provider interface `sdk.GrantValidator`).
- **Updating a box in place:** `tsbox update [--spec box.json | --mem --cpu --pids --entry --params] <box>`,
  `PUT /v1/boxes/{name}` and `Engine.Update`. The new specification is built and checked while the old box keeps
  running; only then the boxes are swapped. A build, check or quota error leaves the old box untouched; if the new
  box does not start, the old specification is started again. Name, storage and log files stay.
- **Metrics:** `GET /v1/metrics` (Prometheus text format) on the socket, and opt-in
  `tsbox daemon --metrics-addr 127.0.0.1:9464`, which serves only `GET /metrics` over TCP. Boxes by state, limits,
  memory, CPU, PIDs, OOM kills, script restarts, and `tsbox_sdk_calls_total` by box, SDK, method and result
  (`Engine.SDKCalls`).
- **Tenant quotas:** `tsbox daemon --tenant-label tenant --tenant-quota boxes=10,memory=2Gi,cpu=4,pids=1024`
  (`WithTenantQuotas`, `ParseQuota`) limits the boxes of every tenant together: the number of boxes always, memory,
  CPU and PIDs of the running ones. Usage under `GET /v1/tenants` (`Engine.Tenants`) and in the metrics; the error
  code is `quota` (HTTP 409).
- `tsbox run --label key=value` (repeatable). Keys starting with `tsbox.` are reserved for projects.
- Fuzz targets for cron expressions and tenant quotas.

### Changed

- **Box cgroups per engine:** gVisor and Firecracker put boxes below `/sys/fs/cgroup/tsbox/<8 hex digits of the
  state directory>/<box>` instead of `/sys/fs/cgroup/tsbox/<box>`; `Engine.Close` removes the parent once it is
  empty.
- **gVisor start ~1 s faster:** init measures the RSS baseline of an empty Deno only at the first start of a
  rootfs and init binary; later starts get the remembered value (`<state>/baseline-rss.json`). Until init
  ready: 1.3 s → 0.26 s; one script ready: 1.67 s → 0.62 s.
- **Less work per start:** the rootfs fingerprint is reused for a minute while the rootfs directory is
  unchanged, and the hash of the tsbox binary is cached by size and mtime (together 70–120 ms per gVisor start).
- **Old binaries are cleaned up:** gVisor removes init copies of older tsbox binaries (12 MiB each, kept for ever
  before); Firecracker removes rootfs images of older binaries at once (about 470 MB each, kept for 7 days before).
- **External SDK providers** end one minute after their last session (`extproc.Config.IdleTimeout`) instead of
  running until the engine closes; the next use starts them again.

- **kv on-disk format:** data now lives in `<state>/kv/<storage>/v2/` as a snapshot `<script>.json` (versions and
  expiry) plus a journal `<script>.log`: a write appends one synced line instead of rewriting the namespace
  (200 small writes to a full 1 MiB namespace: 2 s → 0.24 s), the snapshot is rewritten atomically and synced
  once the journal is larger. A torn last journal line is dropped; a damaged snapshot is moved aside
  (`.damaged-<time>`) instead of blocking the namespace.
  Files of tsbox ≤ 0.3 (`<state>/kv/<storage>/<script>.json`) are migrated on first access and then removed, so
  an older tsbox no longer sees the data after an upgrade. Back up `<state>/kv` before upgrading if you might
  go back.

### Fixed

- Two engines or daemons with different state directories shared the cgroup of a box name: under gVisor the
  second box ran with the limits of the first, and killing one ended both; under Firecracker the second did not
  start.
- `Box.Stop` while the box was starting returned "does not end" after 20 s, and the box then ran anyway. Stop now
  ends a starting box (Start returns "stopped while starting").
- kv: no fsync before replacing the file; a damaged file made the namespace unusable.
- An external provider got two `close` frames for one session on some paths; a session whose open timed out
  stayed registered.
- `Box.Wait` called between `Create` and `Start` never returned.
- Script params were not checked: above ~32 KiB (Windows) or 128 KiB (Linux) the start failed with `spawn_failed`,
  above 1 MiB the script stayed `starting` for ever. Params must now be valid JSON of at most 64 KiB
  (`MaxParams`; 8 KiB with the dev driver on Windows, `MaxParamsWindows`).
- Log lines over the rate limit (20/s, burst 100 per script) vanished without a trace. They are now counted
  (`ScriptStatus.DroppedLogLines`, metric `tsbox_script_log_lines_dropped_total`) and reported by a line
  "tsbox: N log lines dropped".
- SDK rate limits started with a full burst at every script restart (`--restart always` doubled the allowed
  rate); the buckets now belong to the script.
- The watchdog measured the box while holding its lock (under Firecracker a vsock round trip of up to 3 s that
  blocked the box's API); the OOM check at a killed script is bounded to 1 s.
- Build sandbox: an import outside the script's directory failed with "Type error in the script"; it now gets
  its own hint. SECURITY.md names what a build reads as a known limit.
- http: the SSRF check missed several special-purpose ranges (0.0.0.0/8, 198.18.0.0/15, 240.0.0.0/4, documentation
  ranges, Teredo, local-use NAT64, …) and NAT64/6to4 addresses that embed a private IPv4 address
  (`64:ff9b::7f00:1` = 127.0.0.1).
- http: a response below `maxBody` that does not fit an SDK result as JSON (escaped body plus headers, at most
  1020 KiB) now fails with a message that says so instead of "result larger than 1020Ki".
- dev driver: one leaked file descriptor per box whose start failed while setting limits or `oom_score_adj`.
- The messages of canceled SDK calls and of provider panics were not in English.
- Docs: SECURITY.md called gvisor the default driver; `Box.Emit` said a full queue drops the event per script
  (it is dropped for all recipients).
- A CPU limit of NaN passed `Limits.Validate` (every comparison with NaN is false; reachable through the Go API,
  not through tsboxd, since JSON cannot carry NaN). With tenant quotas it also turned the CPU sum into NaN, so
  every later CPU quota check passed.
- Data race in the test `TestInterrupt` (it read the child's output while `os/exec` was writing it).

Fixed before release in the features above:

- `WithKVStore` had no effect: the engine always created the default `FileStore`.
- `Engine.Update` checked only the number of boxes before stopping the old box; an update beyond the memory, CPU
  or PID quota stopped the old box and brought it back only through the rollback (a restart).
- After a failed update, tsboxd kept pointing at the stopped old box while the engine ran the rollback box:
  `tsbox ps` showed the box stopped, and `stop`/`rm` did not reach the running one.
- Concurrent `Engine.Create` calls of one tenant could all pass the box quota (the count was taken outside the
  engine lock). tsboxd serialized creates itself; the library API did not.
- `--tenant-quota cpu=nan` (or `inf`) was accepted and meant "unlimited".
- The example in the docs of `@tsbox/inbox` sent the topic `inbox:message` instead of `ping`.
