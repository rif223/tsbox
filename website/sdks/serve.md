# @tsbox/serve

Incoming HTTP – without network in the box. The gateway of tsboxd hands each request to the script as an event;
the script answers with a standard `Response`.

```bash
tsbox daemon --gateway 127.0.0.1:8080          # once, on the daemon
tsbox run -d --expose --name bot --driver gvisor bot.ts
curl http://127.0.0.1:8080/bot/
```

```ts
import { serve } from "@tsbox/serve";

serve(async (req) => Response.json({ ok: true }));          // http://<gateway>/<box>/
serve("admin", (req) => new Response("admin area"));       // http://<gateway>/<box>/admin/
```

The guide [Incoming HTTP](/guide/http-gateway) explains the gateway; this page is the API reference.

## API

```ts
type Handler = (req: Request, info: RequestInfo) => Response | Promise<Response>;

interface RequestInfo {
  remoteAddr: string;   // client address as the gateway saw it (also in X-Forwarded-For)
  endpoint: string;     // "" for the default endpoint, else its name
  prefix: string;       // what the gateway removed from the path, e.g. "/bot" or "/bot/admin"
}

function serve(handler: Handler): () => void;
function serve(name: string, handler: Handler): () => void;

const MAX_BODY: number;  // 512 KiB – largest response body
```

- `serve(handler)` serves the default endpoint `/<box>/`; `serve("admin", handler)` serves `/<box>/admin/`
  (names: `a-z`, `0-9`, `_`, `-`).
- A later call for the same endpoint replaces the handler. The returned function stops serving it.
- `serve()` keeps the script running.
- An exception, or a result that is not a `Response`, becomes a **500**. A response body above 512 KiB also
  becomes a 500.

## Activation

`serve` is activated by exposing the box: `tsbox run --expose`, `"expose": true` in `tsbox.json` or
`BoxSpec.Expose`. To pass settings on the CLI, also name it: `--sdk serve --sdk-config serve:…`.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `token` | – | secret (`env:`/`file:`); only requests with `Authorization: Bearer <token>` get through, else 401 |
| `timeout` | `30s` (max `5m`) | time for the script's answer; then 504 |
| `maxBody` | `512Ki` (max) | largest request body; larger ones get 413 |
| `rate` | `50/s` | requests per second for the box; above it 429 |
| `burst` | `100` | burst of the request rate |
| `concurrency` | `16` (max 256) | requests of the box at the same time; above it 503 |

## Not supported

Streaming request or response bodies, WebSockets (501), server-sent events, and cookies (`Set-Cookie` is dropped,
because all boxes share the gateway's origin).

## Protocol

For SDK authors: the provider emits the event `request` `{id, endpoint, method, url, headers, body (base64),
remote}` to one script of the endpoint (round robin). The script answers with the method `respond` `{id,
status 200–599, headers, body (base64)}` and registers endpoints with `endpoint` `{name, remove}`.
Metric: `tsbox_gateway_requests_total{box,code}`.
