# Incoming HTTP (gateway)

Boxes have **no network and no ports**. Still, a script can answer HTTP requests: tsboxd has one address for
incoming HTTP – the **gateway** – and hands each request to the box as a frame. The box never gets a socket.

```
client ──HTTP──▶ tsboxd gateway :8080 ──/bot/…──▶ box "bot" ──frame──▶ serve(handler) in the script
```

## 1. Turn on the gateway

The gateway is off by default. Give tsboxd an address:

```bash
tsbox daemon --gateway 127.0.0.1:8080      # or TSBOX_GATEWAY=127.0.0.1:8080
```

With `tsbox setup` on Linux, add `TSBOX_GATEWAY` to the systemd unit's environment (see
[Running tsboxd](/operations/daemon#configuration)). The gateway is its own listener – it never serves the API.

## 2. Serve from a script

```ts
// web.ts
import { serve } from "@tsbox/serve";

serve(async (req, info) => {
  const url = new URL(req.url);
  if (req.method === "POST") {
    return Response.json({ ok: true, got: await req.json() });
  }
  return new Response(`hello from ${url.pathname} (prefix ${info.prefix})`);
});

serve("admin", () => new Response("admin area"));
```

## 3. Expose the box

::: code-group

```bash [CLI]
tsbox run -d --expose --name web --driver gvisor web.ts
```

```jsonc [tsbox.json]
"web": { "driver": "gvisor", "expose": true, "scripts": { "main": { "entry": "web.ts" } } }
```

:::

```bash
curl http://127.0.0.1:8080/web/          # → serve(handler)
curl http://127.0.0.1:8080/web/admin/    # → serve("admin", handler)
```

Exposing a box activates `@tsbox/serve` for it. Box names are unique per daemon, so the path is too. `/web`
redirects to `/web/`.

## Paths and headers

| Endpoint | URL | `info.prefix` |
|---|---|---|
| `serve(handler)` | `/<box>/…` | `/<box>` |
| `serve("admin", handler)` | `/<box>/admin/…` | `/<box>/admin` |

- The handler sees the path **without the prefix**; the prefix is in `X-Forwarded-Prefix` and `info.prefix`.
  Prepend it to absolute links.
- `Location: /…` redirects keep the prefix automatically. Redirects to other hosts are dropped (no open
  redirect through the gateway); absolute URLs to the gateway's own host stay.
- The gateway sets `X-Forwarded-For`, `-Proto`, `-Host` and `-Prefix` itself and drops client values – the client
  address cannot be faked. Hop-by-hop headers are removed.
- Several scripts serving the same endpoint get requests in turn (round robin).
- Endpoint names: `a-z`, `0-9`, `_`, `-`.

## Limits and errors

Per box, configurable with `--sdk-config serve:<name>=<value>` (with `--sdk serve`) or `"config"` in `tsbox.json`:

| Setting | Default | Max | Exceeded → |
|---|---|---|---|
| `maxBody` (request) | `512Ki` | `512Ki` | 413 |
| response body | 512 KiB | – | 500 |
| `timeout` | `30s` | `5m` | 504 |
| `rate` / `burst` | `50/s` / `100` | – | 429 |
| `concurrency` | `16` | `256` | 503 |
| `token` | – | – | 401 without `Authorization: Bearer <token>` |

Other answers of the gateway:

| Status | When |
|---|---|
| 404 | unknown box, or the box is not exposed |
| 503 | the box is stopped, or no script serves the endpoint |
| 501 | WebSocket upgrade (not supported) |
| 500 | the handler threw or did not return a `Response` |

Streaming, WebSockets and server-sent events are not supported.

## Protecting a box with a token

```bash
export WEB_TOKEN=$(openssl rand -hex 32)
tsbox run -d --expose --name web --driver gvisor \
  --sdk serve --sdk-config serve:token=env:WEB_TOKEN web.ts

curl -H "Authorization: Bearer $WEB_TOKEN" http://127.0.0.1:8080/web/
```

The token stays on the host; the script never sees it.

## One origin for all boxes

All exposed boxes share the gateway's origin. To keep them from reading each other's cookies or scripting each
other's pages, the gateway **drops `Set-Cookie`** and adds **`Content-Security-Policy: sandbox`** to every
response. Do not build logins on that origin.

For TLS or a host name per box, put a reverse proxy in front – see
[Gateway in production](/operations/gateway).

## Listing routes

```bash
tsbox ps                                  # ROUTE column
curl --unix-socket /run/tsbox/tsboxd.sock http://tsboxd/v1/routes
```

`GET /v1/routes` lists the gateway and all exposed boxes (also stopped ones) with their path and endpoints. Go:
`Engine.Routes()`, `client.Routes()`; the handler itself is `Engine.GatewayHandler()`.
