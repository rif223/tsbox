# HTTP API (tsboxd)

tsboxd serves a local JSON API under `/v1` – on a Unix socket (Linux, macOS) or a named pipe (Windows), never on
TCP. Streams are NDJSON. The [Go client](/guide/go-client) wraps all of it.

```bash
curl --unix-socket /run/tsbox/tsboxd.sock http://tsboxd/v1/info
curl --unix-socket /run/tsbox/tsboxd.sock 'http://tsboxd/v1/boxes?all=1'
```

::: warning Access = control
Whoever can reach the socket controls the daemon and starts boxes with its rights – like the Docker socket. Never
expose it; put your own authenticated API in front for other users.
:::

## Addresses

| | Linux / macOS | Windows |
|---|---|---|
| User daemon | `<state>/run/tsboxd.sock` (dir 0700, socket 0600; long paths → `$XDG_RUNTIME_DIR/tsbox/<hash>.sock` or `/tmp/tsbox-<uid>/`) | `\\.\pipe\tsboxd-<hash(SID, state)>`, DACL for the user only |
| System daemon | `/run/tsbox/tsboxd.sock` (dir 0750, socket 0660 `root:tsbox`) | – |

## Endpoints

### Daemon

| Method | Path | |
|---|---|---|
| `GET` | `/v1/info` | version, drivers (`drivers` with availability and reason), profiles, gateway |
| `GET` | `/v1/metrics` | Prometheus text – see [Metrics](./metrics) |
| `GET` | `/v1/tenants` | usage per tenant |
| `GET` | `/v1/routes` | gateway address and exposed boxes with path and endpoints |
| `POST` | `/v1/shutdown` | end the daemon |

### Boxes

| Method | Path | Body / query | |
|---|---|---|---|
| `GET` | `/v1/boxes` | `?all=` | list |
| `HEAD` | `/v1/contexts/{sha256}` | | 200 if tsboxd has this build context, 404 otherwise |
| `PUT` | `/v1/contexts/{sha256}` | tar | upload a script's directory (files and directories only, ≤ 192 MiB, ≤ 20000 entries; the SHA-256 of the body must match); `scripts[].context` names it |
| `POST` | `/v1/boxes` | `{spec, start, autoRemove, attach, env}` | create; with `attach` a stream of logs, events and the final status (if it breaks, the box is stopped) |
| `GET` | `/v1/boxes/{name}` | | inspect |
| `PUT` | `/v1/boxes/{name}` | `{spec, env, grace}` | update: build and check first, then swap |
| `DELETE` | `/v1/boxes/{name}` | `?force=true` | remove |
| `POST` | `/v1/boxes/{name}/start` | `{env}` | start |
| `POST` | `/v1/boxes/{name}/stop` | `?grace=5s` | stop |
| `POST` | `/v1/boxes/{name}/restart` | `?grace=5s` | restart |
| `POST` | `/v1/boxes/{name}/emit` | `{sdk, event, script, payload}` | default `inbox`/`message`; answer `{delivered}` |
| `POST` | `/v1/boxes/{name}/health` | `?script=` | health checks now; answer `[{script, result, message, tookMs, health}]` |
| `GET` | `/v1/boxes/{name}/logs` | `?follow&since&script&tail` | log lines (NDJSON) |

### Monitoring

| Method | Path | Query | |
|---|---|---|---|
| `GET` | `/v1/stats` | `?box&stream` | resource usage (with `stream` once per second) |
| `GET` | `/v1/events` | `?since&box` | events (NDJSON stream) |

### kv

| Method | Path | Query | |
|---|---|---|---|
| `GET` | `/v1/kv` | | storage areas and scripts with data: keys, bytes, last change |
| `GET` | `/v1/kv/{storage}/{script}` | `?after=&limit=` | entries page by page (value, version, expiry; ≤ 500 per page) |
| `DELETE` | `/v1/kv/{storage}` | | delete the data of a storage area; `in_use` while a box uses it |

### SDKs

| Method | Path | |
|---|---|---|
| `POST` | `/v1/sdks/{name}/release` | end the SDK's provider processes (used by `tsbox sdk add/rm`) |

## Errors

```json
{"error": {"code": "not_found", "message": "box \"bot\" not found"}}
```

| Code | HTTP | Meaning |
|---|---|---|
| `invalid` | 400 | invalid request or specification (request bodies are strict: unknown fields are errors) |
| `build` | 400 | the build failed (type error, missing import, SDK not activated) |
| `not_found` | 404 | unknown box |
| `conflict` | 409 | name taken, box running, … |
| `in_use` | 409 | e.g. an SDK used by a running box, a kv storage area used by a box |
| `not_running` | 409 | the box is not running |
| `quota` | 409 | tenant quota exceeded |
| `internal` | 500 | anything else |
| `not_supported` | 501 | e.g. a kv store without listing or deleting |
| `timeout` | 504 | the operation timed out |
