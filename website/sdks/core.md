# @tsbox/core

The basic functions of every script. Always available – no `--sdk` needed.

```ts
import { call, health, keepAlive, on, ready, script, SdkError } from "@tsbox/core";
```

## `script`

```ts
const script: { readonly name: string; readonly params: unknown };
```

Name and (non-secret) parameters of this script.

```ts
console.log(script.name);                         // "main"
const { channel } = script.params as { channel: string };
```

## `call()`

```ts
function call<T = unknown>(sdk: string, method: string, params?: unknown, timeoutMs?: number): Promise<T>;
```

Calls a method of an SDK. Errors arrive as [`SdkError`](#sdkerror). SDK modules wrap this function; use it
directly for SDKs without a module or for testing.

```ts
const { value } = await call<{ value: number }>("kv", "incr", { key: "visits", by: 1 });
```

## `on()`

```ts
function on<T = unknown>(sdk: string, event: string, handler: (payload: T) => void): () => void;
```

Subscribes to an SDK event. **As long as a subscription exists, the script keeps running.** Returns the
unsubscribe function.

```ts
const stop = on<{ n: number }>("echo", "tick", (p) => console.log("tick", p.n));
// …
stop();
```

## `keepAlive()`

```ts
function keepAlive(): () => void;
```

Keeps the script alive until the returned function is called – for services that do not subscribe to anything
(e.g. only use timers).

```ts
const release = keepAlive();
setInterval(work, 60_000);
```

## `ready()`

```ts
function ready(): void;
```

Reports "ready" to the host: the script's state becomes `ready` and the event `script_ready` is emitted. Opt-in;
the [start boost](/guide/limits#cpu-boost-at-start) waits for it.

## `health()`

```ts
type HealthResult = void | boolean | string;
function health(check: () => HealthResult | Promise<HealthResult>): () => void;
```

Registers the health check of this script. Returning nothing or `true` means healthy; `false`, a text (the reason)
or an exception means a failed check. A later call replaces the handler; the returned function removes it. The
handler does **not** keep the script alive. See [Health checks](/guide/health-checks).

```ts
health(async () => (await db.ping()) || "database unreachable");
```

## `SdkError`

```ts
class SdkError extends Error {
  readonly code: string;   // e.g. "permission_denied"
  name: "SdkError";
}
```

```ts
try {
  await fetch("https://example.com");
} catch (e) {
  if (e instanceof SdkError && e.code === "permission_denied") {
    console.error("host not granted");
  } else throw e;
}
```

See [SDK error codes](/reference/sdk-errors).

## Console and stdout

`console.*`, `Deno.stdout` and `Deno.stderr` are captured as log lines; tsbox owns the real stdout (it carries the
frame protocol). Invalid bytes on the protocol channel end the script with reason `protocol`.
