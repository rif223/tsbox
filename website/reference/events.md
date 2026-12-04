# Events

Events are emitted asynchronously and never block; if a receiver is too slow, events are dropped and counted
(`Engine.DroppedEvents()`, metric `tsbox_dropped_total`).

## Shape

```ts
interface Event {
  at: string;          // RFC 3339
  kind: EventKind;
  box: string;
  script?: string;
  exit?: { at: string; reason: ExitReason; code: number; signal?: string; detail?: string };
  detail?: string;
  payload?: unknown;   // script_message
}
```

```json
{"at":"2026-12-04T10:00:00Z","kind":"script_exited","box":"bot","script":"main","exit":{"at":"2026-12-04T10:00:00Z","reason":"timeout","code":137}}
```

## Kinds

| Kind | Source | Detail / payload |
|---|---|---|
| `box_created` | tsboxd | |
| `box_updated` | tsboxd | |
| `box_removed` | tsboxd | |
| `box_started` | engine | |
| `box_exited` | engine | |
| `box_quarantined` | engine | the box hung or died; no automatic restart |
| `script_started` | engine | once per start of a script |
| `script_ready` | engine | the script called `ready()` |
| `script_exited` | engine | `exit` with the [reason](./exit-codes#exit-reasons) |
| `restart_scheduled` | engine | detail: the backoff delay |
| `circuit_open` | engine | detail: e.g. `5 failures in 10m`; the script is `broken` |
| `script_unhealthy` | engine | detail: the reason of the failed check |
| `script_healthy` | engine | |
| `oom` | engine | the kernel ended a script for lack of box memory |
| `integrity_failed` | engine | an artifact did not match its hash |
| `violation` | engine | a protocol or limit violation |
| `script_message` | `@tsbox/inbox` | detail: topic, payload: data |

## Reading events

| | |
|---|---|
| CLI | `tsbox events [--since 1h] [--box bot] [--json]` |
| API | `GET /v1/events?since=<RFC3339>&box=<name>` (NDJSON stream) |
| Go engine | `tsbox.WithEvents(func(ev tsbox.Event) { … })` |
| Go client | `for ev, err := range c.Events(ctx, since, box) { … }` |

tsboxd keeps the last **1000** events in a ring buffer for `--since`.
