/**
 * @tsbox/serve – incoming HTTP without network in the box.
 *
 * ```ts
 * import { serve } from "@tsbox/serve";
 * serve(async (req) => Response.json({ ok: true }));        // http://<gateway>/<box>/
 * serve("admin", (req) => new Response("admin area"));      // http://<gateway>/<box>/admin/
 * ```
 * The box must be exposed (`tsbox run --expose bot.ts`, `"expose": true` in tsbox.json) and tsboxd must run
 * its gateway (`tsbox daemon --gateway 0.0.0.0:8080`). The box itself has no network and no port: the gateway
 * hands each request to one script that serves the endpoint (in turn, if several do). The handler sees the
 * path without the prefix (`/<box>` or `/<box>/<name>`); the prefix is in `X-Forwarded-Prefix` and in
 * `info.prefix`. Each request must be answered within the configured timeout (default 30 s). Bodies are limited
 * to 512 KiB in both directions; streaming, WebSockets and SSE are not supported. All boxes share the
 * gateway's origin, so cookies are dropped. `serve()` keeps the script running.
 * @module
 */
import { call, on } from "@tsbox/core";

/** Largest response body; the host refuses larger ones. */
export const MAX_BODY = 512 << 10;

/** Information about a request that is not part of the standard Request. */
export interface RequestInfo {
  /** Address of the client as the gateway saw it (also in X-Forwarded-For). */
  remoteAddr: string;
  /** The endpoint: "" for the default one, else its name. */
  endpoint: string;
  /** What the gateway removed from the path, e.g. "/bot" or "/bot/admin"; prepend it to absolute links. */
  prefix: string;
}

/** Handles a request; an exception or a non-Response result becomes a 500. */
export type Handler = (req: Request, info: RequestInfo) => Response | Promise<Response>;

interface Incoming {
  id: number;
  endpoint?: string;
  method: string;
  url: string;
  headers: [string, string][];
  body?: string;
  remote?: string;
}

const handlers = new Map<string, Handler>();
let unsubscribe: (() => void) | undefined;

function toBase64(b: Uint8Array): string {
  let s = "";
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return btoa(s);
}

function fromBase64(s: string): Uint8Array<ArrayBuffer> {
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

async function answer(r: Incoming, res: Response): Promise<void> {
  let body: Uint8Array = new Uint8Array(await res.arrayBuffer());
  let status = res.status;
  let headers: [string, string][] = [...res.headers];
  if (body.length > MAX_BODY) {
    console.error(`serve: response of ${body.length} bytes is larger than ${MAX_BODY}, answering 500`);
    body = new TextEncoder().encode("response too large");
    status = 500;
    headers = [["content-type", "text/plain; charset=utf-8"]];
  }
  await call("serve", "respond", { id: r.id, status, headers, body: body.length ? toBase64(body) : undefined });
}

async function handle(r: Incoming): Promise<void> {
  const endpoint = r.endpoint ?? "";
  const handler = handlers.get(endpoint);
  let res: Response;
  try {
    if (!handler) throw new Error(`no handler for the endpoint "${endpoint}"`);
    const init: RequestInit = { method: r.method, headers: r.headers };
    if (r.body && r.method !== "GET" && r.method !== "HEAD") init.body = fromBase64(r.body);
    const req = new Request(r.url, init);
    const out = await handler(req, {
      remoteAddr: r.remote ?? "",
      endpoint,
      prefix: req.headers.get("x-forwarded-prefix") ?? "",
    });
    if (!(out instanceof Response)) throw new TypeError("the serve handler must return a Response");
    res = out;
  } catch (e) {
    console.error("serve: handler failed:", e);
    res = new Response("internal error", { status: 500, headers: { "content-type": "text/plain; charset=utf-8" } });
  }
  try {
    await answer(r, res);
  } catch (e) {
    console.error("serve: respond failed:", e);
  }
}

/**
 * Serves an endpoint of the box: `serve(handler)` the default one (/<box>/), `serve("admin", handler)` the
 * endpoint "admin" (/<box>/admin/; a-z, 0-9, _ and -). A later call for the same endpoint replaces the
 * handler. Returns the function that stops serving it.
 */
export function serve(handler: Handler): () => void;
export function serve(name: string, handler: Handler): () => void;
export function serve(a: string | Handler, b?: Handler): () => void {
  const name = typeof a === "string" ? a : "";
  const handler = typeof a === "string" ? b : a;
  if (typeof handler !== "function") throw new TypeError("serve: a handler function is required");
  const fresh = !handlers.has(name);
  handlers.set(name, handler);
  unsubscribe ??= on<Incoming>("serve", "request", (r) => void handle(r));
  if (fresh) {
    call("serve", "endpoint", { name }).catch((e) => console.error(`serve: endpoint "${name}":`, e));
  }
  return () => {
    if (handlers.get(name) !== handler) return;
    handlers.delete(name);
    call("serve", "endpoint", { name, remove: true }).catch(() => {});
    if (handlers.size === 0) {
      unsubscribe?.();
      unsubscribe = undefined;
    }
  };
}
