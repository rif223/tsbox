# Messages and events

Boxes are isolated, but the **host** – the operator, an embedding application, a web UI – often needs to talk to
the scripts: trigger a reload, push a job, receive a result. tsbox has a generic channel for that.

## Host → script: `tsbox emit`

```ts
// bot.ts
import { inbox } from "@tsbox/inbox";

inbox.on((msg) => {
  if (msg.topic === "reload") reload(msg.data as { force: boolean });
});
```

```bash
tsbox run -d --name bot --driver gvisor --sdk inbox bot.ts
tsbox emit bot reload '{"force":true}'
tsbox emit --script main bot ping      # only one script of the box
```

The box must have the `inbox` SDK activated. `emit` reports to how many scripts the message was queued.
Delivery never blocks (with a full queue the message is dropped and counted); payloads are at most 256 KiB.

| CLI | API | Go |
|---|---|---|
| `tsbox emit <box> <topic> [json]` | `POST /v1/boxes/{name}/emit` | `Box.Emit("inbox", "message", {topic, data}, script)` / `client.Emit` |

## Script → host: `inbox.send`

```ts
await inbox.send("done", { items: 42 });   // topic: 1–64 characters, data: JSON ≤ 16 KiB
```

Each message becomes an engine event of kind `script_message` (detail = topic, payload = data):

```bash
tsbox events --box bot --json
```

```json
{"at":"2026-12-04T10:00:00Z","kind":"script_message","box":"bot","script":"main","detail":"done","payload":{"items":42}}
```

In Go, receive it with `tsbox.WithEvents(func(ev tsbox.Event) { … })` or `client.Events(ctx, since, box)`.

## Raw SDK events

`tsbox emit --event <sdk>:<event>` sends an event of **any** active SDK instead of an inbox message – useful
for testing your own SDKs:

```bash
tsbox emit --event echo:tick bot '{"n":1}'
```

## Engine events

Everything that happens to boxes and scripts is an event:

```bash
tsbox events                 # follow
tsbox events --since 1h      # also the last hour (ring buffer: 1000 events)
tsbox events --box bot --json
```

| Kind | When |
|---|---|
| `box_created`, `box_updated`, `box_removed` | tsboxd changed a box |
| `box_started`, `box_exited`, `box_quarantined` | box lifecycle |
| `script_started`, `script_ready`, `script_exited` | script lifecycle (with the exit reason) |
| `restart_scheduled`, `circuit_open` | restart policy |
| `script_unhealthy`, `script_healthy` | health checks |
| `oom`, `integrity_failed`, `violation` | limits and tampering |
| `script_message` | `inbox.send` |

See the [event reference](/reference/events) for all fields.
