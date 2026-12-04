# Frame protocol (v2)

Everything that crosses a box boundary is a **frame**:

```
u32 big endian length | JSON object        (1 byte … 1 MiB)
```

The codec is strict: unknown fields and types are rejected, IDs are ≤ 2⁵³ − 1, sizes without NaN/Inf. All
parsers are fuzzed (21 targets). `proto.FromScript` and `proto.FromInit` define which types a script or init may
send; anything else ends the script with reason `protocol`.

## Channels

```
host (engine) ◀──stdin/stdout of the sandbox──▶ tsbox-init ◀──pipes per script──▶ script (@tsbox/core)
```

- **Identity comes only from the channel:** the box is the driver's pipe, the script is init's pipe. init always
  overwrites the `sid` in a frame with the one of the pipe it arrived on.
- External SDK providers use the same framing on their stdin/stdout – see
  [External providers](/sdks/external-providers).

## Frame types

| Type | Direction | Fields |
|---|---|---|
| `hello` | init → host | `p{proto, init, uidMode, baselineRss}` |
| `start` / `stop` | host → init | `sid, p{artifact, sha256, uid, heapMiB, rssBytes, threads, timeoutMs, watchdogMs, params}` |
| `call` / `ret` | script → host / back | `id, sdk, m, p` / `id, p \| err{code, msg}` |
| `sub` / `unsub` | script → host | `sdk, events[]` |
| `event` | host → script | `sdk, name, p` |
| `ready` | script → host | – |
| `log` | script → host | `level, msg` |
| `stats` | script → host | `p{heapUsed, heapTotal, external}` |
| `alive` | script → init | heartbeat; init forwards only the first one of every start (`starting` → `running`) |
| `pstats` | init → host | `p[{sid, rss, cpuNs, threads}]` |
| `exit` | init → host | `sid, p{code, signal, reason, detail}` |
| `ping` / `pong` | host ↔ init | `id` (box watchdog) |
| `health_probe` / `health` | host → script / script → host | `sid, id` / `id, p{status: ok \| fail \| none, msg}`; `health` without id: the script registered a handler |
| `init`, `init_ok`, `open`, `opened`, `close`, `emit` | engine ⇄ external provider | see [External providers](/sdks/external-providers) |

## Guarantees

- No secret is ever part of a frame into the box: `start` carries the artifact, hash, UID, limits and the
  non-secret parameters only.
- Every queue is bounded. A script that does not read its frames is ended (`backpressure`); a provider that emits
  into a full queue gets `ErrQueueFull`, and the event is counted as dropped.
- init checks the artifact's SHA-256 before every start (`integrity`).
