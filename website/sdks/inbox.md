# @tsbox/inbox

Messages between the host and the script: the host sends messages **in**, the script sends messages **out**.

```bash
tsbox run -d --name bot --driver gvisor --sdk inbox bot.ts
```

```ts
import { inbox } from "@tsbox/inbox";

inbox.on((msg) => {                              // tsbox emit bot ping
  if (msg.topic === "ping") inbox.send("pong", { at: Date.now() });
});
```

```bash
tsbox emit bot ping
tsbox events --box bot      # → script_message  detail=pong
```

## API

```ts
interface Message<T = unknown> {
  topic: string;
  data?: T;
}

const inbox: {
  /** Subscribes to messages from the host; returns the function that ends the subscription. */
  on<T = unknown>(handler: (msg: Message<T>) => void): () => void;
  /** Sends a message to the host (topic: 1–64 characters, data: JSON up to 16 KiB). */
  send(topic: string, data?: unknown): Promise<void>;
};
```

A subscription keeps the script running.

## Sending in

Incoming messages come from whoever controls tsboxd:

| | |
|---|---|
| CLI | `tsbox emit [--script <name>] <box> <topic> [<json>]` |
| API | `POST /v1/boxes/{name}/emit` with `{"payload": {"topic": "…", "data": …}}` |
| Go (engine) | `box.Emit("inbox", "message", map[string]any{"topic": "…", "data": …}, script)` |
| Go (client) | `c.Emit(ctx, name, client.EmitRequest{Payload: …})` |

Payloads up to 256 KiB. Delivery never blocks; with a full queue the message is dropped and counted.

## Sending out

`inbox.send(topic, data)` becomes the engine event `script_message` with `Detail` = topic and `Payload` = data –
visible in `tsbox events`, `GET /v1/events` and `tsbox.WithEvents`.

## Limits

| Method | Rate | Burst | Concurrency | Max params |
|---|---|---|---|---|
| `send` | 20/s | 40 | 8 | 16 KiB |
