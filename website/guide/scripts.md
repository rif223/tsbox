# Scripts and @tsbox/core

Every script in a box can import `@tsbox/core`. It is small on purpose: the script's identity, SDK calls,
events, lifetime and health. Everything else comes from [SDKs](/sdks/).

```ts
import { call, health, keepAlive, on, ready, script, SdkError } from "@tsbox/core";
```

## What a script can and cannot do

A script is a normal Deno program, bundled into one file. It runs **without any `--allow-*` permission**:

| Works | Does not work |
|---|---|
| all of JavaScript / TypeScript, Web APIs (`URL`, `TextEncoder`, `crypto.subtle`, `Response`, …) | `Deno.env`, files, `Deno.Command`, FFI, `Deno.connect`, global `fetch` to the network |
| relative imports and JSON imports – **inlined at build time** | remote imports (`https://…`), `npm:` and `jsr:` specifiers at run time |
| `console.*` and `Deno.stdout` – they end up in the log | dynamic imports of anything that is not in the bundle |
| timers, promises, `queueMicrotask` | workers, `node:` modules that need permissions |
| `@tsbox/core` and the SDKs activated for the box | SDKs that were not activated (the build fails) |

The build runs `deno bundle --check --no-remote --no-npm`: type errors abort it, and errors at run time show the
file and line of your **source** (the bundle carries a source map).

## Identity: `script`

```ts
import { script } from "@tsbox/core";

console.log(script.name);    // "main" (the script's name in the box)
console.log(script.params);  // the JSON from --params / "params" – never secret
```

See [Parameters and secrets](./params-and-secrets).

## Logging

`console.log`, `console.error` and writes to `Deno.stdout` / `Deno.stderr` are captured as log lines of the
script. For structured lines with levels and fields use [`@tsbox/log`](/sdks/log).

Each script may log **20 lines/s** (burst 100). Lines above that are dropped and counted; tsbox writes a line
`tsbox: N log lines dropped` before the next line that passes.

## When does a script end?

A script ends **by itself as soon as its event loop is empty** – just like `deno run`. Anything that should run
permanently has to stay alive:

```ts
import { keepAlive } from "@tsbox/core";

const release = keepAlive();     // keeps the script running
// … later, to end it gracefully:
release();
```

Subscriptions keep a script alive as well: `on(...)`, `inbox.on(...)`, `cron.on(...)` and `serve(...)` all do.
A `health()` handler does **not**.

The exit code is the one from `Deno.exit(n)` (only with the runtime `deno`); an unhandled error means exit code `1`.

## Ready

```ts
import { ready } from "@tsbox/core";

await connectToSomething();
ready();      // event script_ready, state "ready"
```

`ready()` is opt-in. Without it a script is `running` as soon as its first frame arrives (first heartbeat, log
line or SDK call). With [`--start-cpu`](./limits#cpu-boost-at-start) the start boost lasts until every script
is ready or has ended.

## Calling SDKs directly: `call` and `on`

SDK modules are thin wrappers over two functions:

```ts
import { call, on, SdkError } from "@tsbox/core";

try {
  const r = await call<{ value: number }>("kv", "incr", { key: "n", by: 1 });
} catch (e) {
  if (e instanceof SdkError && e.code === "rate_limited") { /* back off */ }
}

const unsubscribe = on<{ n: number }>("echo", "tick", (p) => console.log(p.n));
```

- `call(sdk, method, params?, timeoutMs?)` returns the result or throws an `SdkError` with a `code`
  (`not_found`, `permission_denied`, `too_large`, `rate_limited`, `timeout`, …) – see
  [SDK error codes](/reference/sdk-errors).
- `on(sdk, event, handler)` subscribes to an SDK event and returns the function that ends the subscription.

## Health

```ts
import { health } from "@tsbox/core";

health(() => ws.connected || "websocket disconnected");
```

The handler returns nothing or `true` (healthy), or `false`, a text or throws (unhealthy). It may be async.
See [Health checks](./health-checks).

## Script states

| State | Meaning |
|---|---|
| `pending` | not started yet |
| `starting` | process started, `@tsbox/core` not up yet |
| `running` | the first frame of the script arrived |
| `ready` | the script called `ready()` (opt-in) |
| `exited` | ended – see the [exit reason](/reference/exit-codes#exit-reasons) |
| `backoff` | waiting for the next restart |
| `broken` | the circuit breaker opened: too many failures in the window |

`tsbox ps` additionally shows the health, e.g. `running (unhealthy)`.

## Several scripts in one box

A box can hold several scripts (in `tsbox.json` or with the Go API). Each one is its own Deno process with its
own UID, limits and restart policy. They share the box limits and the box's SDK activations, but each has its own
kv namespace.

```jsonc
"scripts": {
  "main": { "entry": "src/bot.ts" },
  "cron": { "entry": "src/cron.ts", "restart": "always" }
}
```

::: warning One trust domain
Scripts in the same box cannot signal or ptrace each other, but under gVisor they can read each other's
`cmdline` and `status`. Put code that must not see each other into separate boxes.
:::
