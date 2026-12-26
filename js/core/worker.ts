/**
 * Worker-style handlers (rtbench trigger prototype). The build imports the script as a module and passes it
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
    if (!(out instanceof Response)) throw new TypeError("fetch must return a Response");
    res = out;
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
    await transport.call("serve", "respond", { id: r.id, status, headers, body: body.length ? toBase64(body) : undefined });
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
  await transport.call("triggers", "ack", { batch: b.batch, ok, error, acks: [...acks], retries: r
  }).catch((e) => console.error("queue: ack:", e));
}

/** Called by the generated entry with the script's module namespace. */
export function attach(mod: unknown): void {
  const w = (mod as Any)?.default;
  if (!w || (typeof w !== "object" && typeof w !== "function")) return;
  const env = {};
  if (typeof w.fetch === "function") {
    transport.on("serve", "request", (p) => void onFetch(w, env, p as Incoming));
    transport.call("serve", "endpoint", { name: "" }).catch((e) =>
      console.error("fetch: no HTTP for this box (tsbox.json \"http\"):", e)
    );
  }
  if (typeof w.scheduled === "function") {
    transport.on("triggers", "scheduled", (p) => void onScheduled(w, env, p as Any));
  }
  if (typeof w.queue === "function") {
    transport.on("triggers", "queue", (p) => void onQueue(w, env, p as Any));
  }
}
