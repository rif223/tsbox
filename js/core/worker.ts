/**
 * Worker-style handlers . The build imports the script as a module and passes it
 * here: if its default export has `fetch`, `scheduled` or `queue`, tsbox calls them.
 *
 * ```ts
 * export default {
 *   fetch(req: Request) { return new Response("hi"); },            // tsbox.json "http"
 *   scheduled(event) { console.log(event.cron); },                // tsbox.json "triggers.cron"
 *   async queue(batch) { for (const m of batch.messages) m.ack(); } // tsbox.json "triggers.queues.consume"
 * };
 * ```
 * fetch uses @tsbox/serve's events (default endpoint), scheduled and queue the built-in SDK "triggers".
 * Only scripts with "export default" get this entry (internal/build entryFor).
 * @module
 */
import { transport } from "./transport.ts";

// deno-lint-ignore no-explicit-any
type Any = any;

interface Incoming {
  id: number;
  endpoint?: string;
  method: string;
  url: string;
  headers: [string, string][];
  body?: string;
  remote?: string;
  webSocket?: boolean;
}

const MAX_BODY = 512 << 10;

function toBase64(b: Uint8Array): string {
  let s = "";
  for (let i = 0; i < b.length; i += 0x8000) s += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return btoa(s);
}

function fromBase64(s: string): Uint8Array {
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

// ---- WebSockets (Cloudflare style) ----------------------------------------------------------------------
// const { 0: client, 1: server } = new WebSocketPair(); server.accept();
// server.addEventListener("message", (e) => server.send(e.data));
// return new Response(null, { status: 101, webSocket: client });
// The gateway speaks the WebSocket protocol; messages travel as events "ws" of @tsbox/serve and the method
// "ws" (one batch in flight, so the order holds). Needs tsbox.json "http": {"webSocket": {}}.

declare global {
  /** Cloudflare-style pair: [0] goes into the Response (status 101), [1] is the server end (accept()). */
  var WebSocketPair: { new (): { 0: WebSocket; 1: WebSocket } };
  interface WebSocket {
    /** Server end of a WebSocketPair: start receiving messages. */
    accept(): void;
  }
  interface ResponseInit {
    /** With status 101: the client end of a WebSocketPair (http.webSocket in tsbox.json). */
    webSocket?: WebSocket | null;
  }
}

const WS_MAX_MESSAGE = 512 << 10;
const WS_MAX_BUFFERED = 256; // messages before accept()
const WS_BATCH_BYTES = 900 << 10;

type WSItem = { id: number; data?: string; b64?: string; close?: { code: number; reason: string } };
const sockets = new Map<number, TsboxWebSocket>();
let outbox: WSItem[] = [];
let sending = false;

function flush(): void {
  if (sending || outbox.length === 0) return;
  let size = 0, n = 0;
  while (n < outbox.length && n < 1024) {
    const it = outbox[n];
    size += (it.data?.length ?? 0) * 3 + (it.b64?.length ?? 0) + 64;
    if (n > 0 && size > WS_BATCH_BYTES) break;
    n++;
  }
  const items = outbox.slice(0, n);
  outbox = outbox.slice(n);
  sending = true;
  transport.call("serve", "ws", { items }).then((r: Any) => {
    for (const id of (r?.closed ?? []) as number[]) sockets.get(id)?._gone(1006, "");
  }, (e) => {
    console.error("WebSocket send failed:", e);
    for (const it of items) sockets.get(it.id)?._gone(1011, "send failed");
  }).finally(() => {
    sending = false;
    flush();
  });
}

type WSListener = (ev: Any) => void;

class TsboxWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  readyState = 0;
  onmessage: WSListener | null = null;
  onclose: WSListener | null = null;
  onerror: WSListener | null = null;
  _id = 0;
  _peer: TsboxWebSocket | null = null;
  _server = false;
  _accepted = false;
  _buffered: Any[] = [];
  _listeners = new Map<string, Set<WSListener>>();

  accept(): void {
    if (!this._server) throw new TypeError("accept() belongs to the server end of the WebSocketPair");
    if (this._accepted) return;
    this._accepted = true;
    if (this.readyState === 0) this.readyState = 1;
    const b = this._buffered;
    this._buffered = [];
    for (const ev of b) this._dispatch(ev.type, ev);
  }
  addEventListener(type: string, fn: WSListener): void {
    let s = this._listeners.get(type);
    if (!s) this._listeners.set(type, s = new Set());
    s.add(fn);
  }
  removeEventListener(type: string, fn: WSListener): void {
    this._listeners.get(type)?.delete(fn);
  }
  send(data: string | ArrayBuffer | ArrayBufferView): void {
    if (!this._server || !this._accepted) throw new TypeError("send() needs the accepted server end");
    if (this.readyState !== 1) throw new TypeError("WebSocket is not open");
    if (typeof data === "string") {
      if (data.length > WS_MAX_MESSAGE) throw new RangeError(`message larger than ${WS_MAX_MESSAGE} bytes`);
      outbox.push({ id: this._id, data });
    } else {
      const u8 = data instanceof ArrayBuffer
        ? new Uint8Array(data)
        : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
      if (u8.length > WS_MAX_MESSAGE) throw new RangeError(`message larger than ${WS_MAX_MESSAGE} bytes`);
      outbox.push({ id: this._id, b64: toBase64(u8) });
    }
    flush();
  }
  close(code = 1000, reason = ""): void {
    if (!this._server) throw new TypeError("close() belongs to the server end");
    if (this.readyState >= 2) return;
    if (code !== 1000 && (code < 3000 || code > 4999)) throw new RangeError("close code: 1000 or 3000-4999");
    this.readyState = 2;
    if (this._id) {
      outbox.push({ id: this._id, close: { code, reason: String(reason).slice(0, 123) } });
      flush();
    }
  }
  _dispatch(type: string, ev: Any): void {
    const on = type === "message"
      ? this.onmessage
      : type === "close"
      ? this.onclose
      : type === "error"
      ? this.onerror
      : null;
    for (const fn of [...(this._listeners.get(type) ?? []), ...(on ? [on] : [])]) {
      try {
        fn(ev);
      } catch (e) {
        console.error(`WebSocket ${type} listener failed:`, e);
      }
    }
  }
  _incoming(p: { type: string; data?: string; b64?: string; code?: number; reason?: string }): void {
    let ev: Any;
    if (p.type === "message") {
      ev = { type: "message", data: p.data !== undefined ? p.data : fromBase64(p.b64 ?? "").buffer };
    } else if (p.type === "close") {
      this._gone(p.code ?? 1005, p.reason ?? "");
      return;
    } else return;
    if (!this._accepted) {
      if (this._buffered.length < WS_MAX_BUFFERED) this._buffered.push(ev);
      return;
    }
    if (this.readyState === 1) this._dispatch("message", ev);
  }
  _gone(code: number, reason: string): void {
    if (this.readyState === 3) return;
    this.readyState = 3;
    sockets.delete(this._id);
    const ev = { type: "close", code, reason, wasClean: code !== 1006 };
    if (!this._accepted) this._buffered.push(ev);
    else this._dispatch("close", ev);
  }
}

class TsboxWebSocketPair {
  0: TsboxWebSocket;
  1: TsboxWebSocket;
  constructor() {
    const client = new TsboxWebSocket(), server = new TsboxWebSocket();
    server._server = true;
    client._peer = server;
    server._peer = client;
    this[0] = client;
    this[1] = server;
  }
}

const BaseResponse = globalThis.Response;
const upgraded = new WeakMap<object, TsboxWebSocket>();

class TsboxResponse extends BaseResponse {
  constructor(body?: BodyInit | null, init?: ResponseInit & { webSocket?: unknown }) {
    if (init?.status === 101) {
      const ws = init.webSocket;
      if (!(ws instanceof TsboxWebSocket) || ws._server || ws._peer === null) {
        throw new RangeError("status 101 needs webSocket: the client end of a WebSocketPair");
      }
      super(null, { headers: init.headers, status: 200 });
      upgraded.set(this, ws);
      Object.defineProperty(this, "status", { get: () => 101 });
      return;
    }
    super(body, init);
  }
  get webSocket(): TsboxWebSocket | null {
    return upgraded.get(this) ?? null;
  }
}

// deno-lint-ignore no-explicit-any
const g = globalThis as any;
g.WebSocketPair = TsboxWebSocketPair;
g.Response = TsboxResponse;

/** The ctx argument of the handlers (Cloudflare style). */
function context() {
  const pending: Promise<unknown>[] = [];
  return {
    ctx: {
      waitUntil(p: Promise<unknown>) {
        pending.push(Promise.resolve(p).catch((e) => console.error("waitUntil:", e)));
      },
      passThroughOnException() {},
    },
    settle: () => Promise.all(pending),
  };
}

function errText(e: unknown): string {
  return e instanceof Error ? `${e.name}: ${e.message}` : String(e);
}

async function onFetch(w: Any, env: Any, r: Incoming): Promise<void> {
  let res: Response;
  const { ctx, settle } = context();
  try {
    const init: RequestInit = { method: r.method, headers: r.headers };
    if (r.body && r.method !== "GET" && r.method !== "HEAD") init.body = fromBase64(r.body) as BodyInit;
    const out = await w.fetch(new Request(r.url, init), env, ctx);
    if (!(out instanceof BaseResponse)) throw new TypeError("fetch must return a Response");
    res = out;
    const client = upgraded.get(res);
    if (client) {
      if (!r.webSocket) throw new TypeError("status 101 answers only a WebSocket upgrade request");
      const server = client._peer!;
      if (server._id) throw new TypeError("this WebSocketPair was used already");
      server._id = r.id;
      sockets.set(r.id, server);
      const headers: [string, string][] = [];
      res.headers.forEach((v, k) => headers.push([k, v]));
      try {
        await transport.call("serve", "respond", { id: r.id, status: 101, ws: true, headers });
      } catch (e) {
        console.error("fetch: WebSocket upgrade failed:", e);
        server._gone(1006, "upgrade failed");
      }
      await settle();
      return;
    }
  } catch (e) {
    console.error("fetch handler failed:", e);
    res = new Response("internal error", { status: 500, headers: { "content-type": "text/plain; charset=utf-8" } });
  }
  let body = new Uint8Array(await res.arrayBuffer());
  let status = res.status;
  let headers: [string, string][] = [];
  res.headers.forEach((v, k) => headers.push([k, v]));
  if (body.length > MAX_BODY) {
    console.error(`fetch: response of ${body.length} bytes is larger than ${MAX_BODY}, answering 500`);
    body = new TextEncoder().encode("response too large");
    status = 500;
    headers = [["content-type", "text/plain; charset=utf-8"]];
  }
  try {
    await transport.call("serve", "respond", {
      id: r.id,
      status,
      headers,
      body: body.length ? toBase64(body) : undefined,
    });
  } catch (e) {
    console.error("fetch: respond failed:", e);
  }
  await settle();
}

async function onScheduled(w: Any, env: Any, ev: { id: string; cron: string; scheduledTime: number }) {
  const { ctx, settle } = context();
  let ok = true, error = "";
  try {
    await w.scheduled({ type: "scheduled", cron: ev.cron, scheduledTime: ev.scheduledTime }, env, ctx);
    await settle();
  } catch (e) {
    ok = false;
    error = errText(e);
    console.error(`scheduled (${ev.cron}) failed:`, e);
  }
  await transport.call("triggers", "done", { id: ev.id, ok, error }).catch((e) => console.error("scheduled: done:", e));
}

interface QMsg {
  id: string;
  body: unknown;
  attempts: number;
  timestamp: number;
}

async function onQueue(w: Any, env: Any, b: { batch: string; queue: string; messages: QMsg[] }) {
  const acks = new Set<string>();
  const retries = new Map<string, number>();
  const messages = b.messages.map((m) => ({
    id: m.id,
    body: m.body,
    attempts: m.attempts,
    timestamp: new Date(m.timestamp),
    ack() {
      retries.delete(m.id);
      acks.add(m.id);
    },
    retry(o?: { delaySeconds?: number }) {
      acks.delete(m.id);
      retries.set(m.id, Math.max(0, Math.floor(o?.delaySeconds ?? -1)));
    },
  }));
  const batch = {
    queue: b.queue,
    messages,
    ackAll() {
      for (const m of messages) m.ack();
    },
    retryAll(o?: { delaySeconds?: number }) {
      for (const m of messages) m.retry(o);
    },
  };
  const { ctx, settle } = context();
  let ok = true, error = "";
  try {
    await w.queue(batch, env, ctx);
    await settle();
  } catch (e) {
    ok = false;
    error = errText(e);
    console.error(`queue ${b.queue} handler failed:`, e);
  }
  // delaySeconds -1: the host's exponential backoff
  const r = [...retries].map(([id, delaySeconds]) => ({ id, delaySeconds }));
  await transport.call("triggers", "ack", { batch: b.batch, ok, error, acks: [...acks], retries: r }).catch((e) =>
    console.error("queue: ack:", e)
  );
}

/** Called by the generated entry with the script's module namespace. */
export function attach(mod: unknown): void {
  const w = (mod as Any)?.default;
  if (!w || (typeof w !== "object" && typeof w !== "function")) return;
  const env = {};
  if (typeof w.fetch === "function") {
    transport.on("serve", "request", (p) => void onFetch(w, env, p as Incoming));
    transport.on("serve", "ws", (p) => sockets.get((p as Any).id)?._incoming(p as Any));
    transport.call("serve", "endpoint", { name: "" }).catch((e) =>
      console.error('fetch: no HTTP for this box (tsbox.json "http"):', e)
    );
  }
  if (typeof w.scheduled === "function") {
    transport.on("triggers", "scheduled", (p) => void onScheduled(w, env, p as Any));
  }
  if (typeof w.queue === "function") {
    transport.on("triggers", "queue", (p) => void onQueue(w, env, p as Any));
  }
}
