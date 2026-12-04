# SDKs

A box has no network, no filesystem and no environment. Everything a script may do beyond computing is an
**SDK**: a TypeScript module the script imports, a provider on the host that does the work, and a manifest that
says what is allowed.

```ts
import { kv } from "@tsbox/kv";
import { fetch } from "@tsbox/http";
```

```bash
tsbox run bot.ts --driver gvisor --sdk kv --sdk http --grant http:host=api.github.com
```

## Bundled SDKs

| SDK | Import | Grants | Provider | Purpose |
|---|---|---|---|---|
| [core](./core) | `@tsbox/core` | – | – | identity, `call`/`on`, `keepAlive`, `ready`, `health` – always available |
| [log](./log) | `@tsbox/log` | – | built-in | structured log lines with levels and fields |
| [kv](./kv) | `@tsbox/kv` | – | built-in | persistent key-value store: versions, counters, TTL, paging |
| [http](./http) | `@tsbox/http` | `host` (required) | built-in | outgoing HTTPS to granted hosts, SSRF-safe |
| [inbox](./inbox) | `@tsbox/inbox` | – | built-in | messages between host and script |
| [cron](./cron) | `@tsbox/cron` | `schedule` (required) | built-in | run code on schedules |
| [serve](./serve) | `@tsbox/serve` | – | built-in | incoming HTTP through the gateway (`--expose`) |
| [echo](./echo) | `@tsbox/echo` | `ticks` | external (Deno) | template for SDKs with an external provider |

The prefix `@tsbox/` is reserved for bundled SDKs. Your own SDKs import as `@sdk/<name>` or any name you choose
in the manifest.

## How an SDK call works

```
script                         host (tsboxd)
──────                         ─────────────────────────────────────────────
kv.incr("n")
 └─ call("kv","incr",{…}) ──▶  1. SDK active, method known?      not_found
     frame over stdout          2. right granted?                 permission_denied
                                3. params ≤ maxParams?            too_large
                                4. rate / burst per script        rate_limited
                                5. concurrency (≤ 16 per script)
                                6. provider.Call(…) with timeout  timeout
                                7. result ≤ maxResult?            too_large
 ◀── result or SdkError ──────
```

The limits for each method come from the SDK's [manifest](./manifest). Errors are thrown as `SdkError` with a
`code` – see [SDK error codes](/reference/sdk-errors).

## Managing SDKs

```bash
tsbox sdk ls                       # bundled and installed SDKs
tsbox sdk info kv                  # methods with limits, rights, settings, events
tsbox sdk add ./sdks/weather       # install from a directory …
tsbox sdk add git+https://github.com/me/tsbox-weather#v1.0.0   # … or a git repository
tsbox sdk rm weather
tsbox sdk init weather --provider go   # scaffold a new SDK
tsbox sdk test ./weather           # run its example.ts in a box
```

You can also use an SDK without installing it: `--sdk ./path/to/sdk`.

## Writing your own

- [Writing your own SDK](./writing-an-sdk) – a 10-minute walkthrough
- [Manifest reference](./manifest)
- [External providers](./external-providers) – any language, frames over stdio
- [Built-in providers in Go](./go-providers) – for applications that embed tsbox
