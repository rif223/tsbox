/**
 * @tsbox/serve – incoming HTTP without network in the box.
 *
 * ```ts
 * import { serve } from "@tsbox/serve";
 * serve(async (req) => {
 *   if (req.method !== "POST") return new Response("nope", { status: 405 });
 *   return Response.json({ ok: true, got: await req.json() });
 * });
 * ```
 * The box publishes a port like with Docker: `tsbox run -p 8101:serve bot.ts` (or `"ports": ["8101:serve"]` in
 * tsbox.json; `auto:serve` takes the next free port of `tsbox daemon --ports`). tsboxd listens on it, the box
 * itself has no network. Each request
 * reaches one script of the box that called `serve()` (in turn, if several did) and must be answered within
 * the configured timeout (default 30 s). Bodies are limited to 512 KiB in both directions; streaming,
 * WebSockets and SSE are not supported. `serve()` keeps the script running.
 * @module
 */
import { call, on } from "@tsbox/core";

/** Largest response body; the host refuses larger ones. */
export const MAX_BODY = 512 << 10;

/** Information about a request that is not part of the standard Request. */
export interface RequestInfo {
  /** Address of the client as tsboxd saw it (also in X-Forwarded-For). */
  remoteAddr: string;
}

/** Handles a request; an exception or a non-Response result becomes a 500. */
export type Handler = (req: Request, info: RequestInfo) => Response | Promise<Response>;

interface Incoming {
  id: number;
  method: string;
  url: string;
  headers: [string, string][];
  body?: string;
  remote?: string;
}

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

async function handle(handler: Handler, r: Incoming): Promise<void> {
  let res: Response;
  try {
    const init: RequestInit = { method: r.method, headers: r.headers };
    if (r.body && r.method !== "GET" && r.method !== "HEAD") init.body = fromBase64(r.body);
    const out = await handler(new Request(r.url, init), { remoteAddr: r.remote ?? "" });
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

/** Answers the requests of the box's route with `handler`. Returns the function that stops serving. */
export function serve(handler: Handler): () => void {
  return on<Incoming>("serve", "request", (r) => void handle(handler, r));
}
