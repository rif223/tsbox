# Triggers: HTTP, Cron, Queues (rtbench prototype)

A script can export handlers in the style of Cloudflare Workers; tsboxd calls them. Works with every
runtime (`--runtime v8|quickjs`) and driver (gVisor, Firecracker, dev).

```ts
import { queue } from "@tsbox/triggers";
export default {
  async fetch(req: Request): Promise<Response> {          // "http"
    await queue("jobs").send({ path: new URL(req.url).pathname });
    return Response.json({ ok: true });
  },
  scheduled(event: { cron: string; scheduledTime: number }) { /* "triggers.cron" */ },
  async queue(batch) {                                       // "triggers.queues.consume"
    for (const m of batch.messages) { m.body; m.attempts; m.ack(); /* or m.retry({ delaySeconds: 30 }) */ }
  },
};
```

`tsbox.json`:

```json
{ "name": "shop", "boxes": {
  "api":  { "driver": "gvisor", "runtime": "quickjs", "scripts": { "main": { "entry": "api.ts" } },
            "http": { "hosts": ["api.shop.example"], "routes": ["/v1/"], "idleTimeout": "5m",
                      "timeout": "10s", "maxBody": "64Ki", "concurrency": 8, "rate": "50/s", "burst": 100 },
            "triggers": { "queues": { "produce": ["jobs"] } } },
  "work": { "driver": "gvisor", "scripts": { "main": { "entry": "work.ts" } },
            "triggers": { "cron": ["*/5 * * * *"], "idleTimeout": "2m",
                          "queues": { "consume": [ { "queue": "jobs", "maxBatch": 10, "maxRetries": 3,
                                                     "retryDelay": "2s", "deadLetter": "jobs-dlq", "timeout": "30s" } ] } } } } }
```

Operator: `tsbox daemon --http-listen 127.0.0.1:8080` (= `--gateway`), optionally with tenants
`--tenant-label tenant --tenant-quota boxes=50 --tenant-http-host 'a=*.a.example' --http-tenant-rate 100/s`.

## HTTP

- `fetch(req, env, ctx)` gets a standard `Request` (URL with the original host and path, the path is not
  stripped) and returns a `Response`. `ctx.waitUntil(p)` is supported. It goes through `@tsbox/serve`'s
  events over the frame protocol, so the box keeps no network.
- Routing: `hosts` (exact or `*.domain`, without port) and `routes` (path prefixes, default `/`). Best match:
  exact host before wildcard before host-less, then the longest prefix. A host claimed by a box never falls
  back to `/<box>/`; unclaimed hosts keep the old `/<box>/` paths. Hosts/routes are unique: a second box
  claiming the same host+route is refused, hosts of another tenant are refused completely.
- Scale to zero: with `idleTimeout` the box stops after that long without requests, cron runs or batches;
  the next request (cron run, message) starts it again. An explicit `tsbox stop` is respected (no wake).
- Limits: body `maxBody` (default 512 KiB, 413), response 512 KiB (500), `timeout` (504), `concurrency` per
  box (503), `rate`/`burst` per box (429), per tenant `--http-tenant-rate` (429), headers 16 KiB and 64
  header lines (431), request headers within `--http-header-timeout` (5 s), connections
  `--http-max-conns` (1024) and `--http-max-conns-per-ip` (64).
- Hardening: only `Content-Length` bodies (any `Transfer-Encoding` → 411 and close: no CL/TE desync);
  duplicate `Content-Length`, two `Host` headers, bare CR → 400 (Go); paths with `.`/`..` segments, `//` or
  encoded slashes → 400; client `X-Forwarded-*`/`Forwarded` and `Cookie` are dropped, `X-Forwarded-For`
  is the real peer; responses lose `Set-Cookie`, get `Content-Security-Policy: sandbox`, `Location` to other
  hosts is dropped; header values with CR/LF are refused by the runtimes' `Headers` and by Go.

## Cron

- `"cron"`: up to 8 expressions (5 fields, `@hourly`…, `@every 2m`); no schedule may run more often than
  once a minute.
- One script gets `scheduled({cron, scheduledTime})`; tsbox waits for its end (at most 5 min).
- **No overlap**: a run that is due while the previous run of the same schedule is still in progress is
  skipped (`cronSkipped`). **Missed runs** (daemon down, box could not be started or was not ready within
  1 min) are not caught up (`cronMissed`). Times are UTC.

## Queues

- Namespaces: tenant (label of `--tenant-label`), else project (`tsbox.project`), else the box. Names
  resolve inside the namespace only, so boxes of another tenant/project never see a queue.
- Producers may only send to queues of their `produce` list; each queue has at most one consumer box.
- `queue(name).send(body, {delaySeconds})` / `sendBatch([...])`: JSON bodies ≤ 128 KiB, ≤ 100 messages and
  256 KiB per call, ≤ 10000 messages per queue, ≤ 64 MiB per namespace, 100 sends/s per script (burst 200).
- Delivery at least once: messages are files under `<state>/queues/<ns>/<queue>/` (fsync), survive daemon
  restarts; one batch per queue in flight; `ack()`, `retry({delaySeconds})`, `ackAll()`, `retryAll()`; a
  handler that returns acks the rest, one that throws (or runs over `timeout`) retries the rest. Backoff
  `retryDelay · 2^(attempt−1)`, at most 15 min. After `maxRetries` further attempts the message goes to
  `deadLetter` (or is dropped and logged).
- `tsbox inspect` shows counters under `"triggers"`.
