/**
 * Script side of tsbox: stdin/stdout to tsbox-init. stdout belongs exclusively to the protocol – console.*
 * and Deno.stdout are therefore redirected to log frames.
 *
 * Lifetime: stdin is only read "referenced" while something expects an answer (open calls, event
 * subscriptions, keepAlive). Otherwise the process ends like a normal Deno script as soon as its event
 * loop is empty (spike g, docs/gvisor-spike.md).
 * @module
 */
import { encodeFrame, type Frame, FrameDecoder } from "./frames.ts";
import { host, type ReadHandle } from "./host.ts";

const CALL_TIMEOUT_MS = 60_000;
const ALIVE_INTERVAL_MS = 1_000;
const STATS_INTERVAL_MS = 10_000;
const MAX_LOG = 4096;
const MAX_HEALTH_MSG = 512;

/** Result of a health check handler: void/true = healthy, false or a text (the reason) = unhealthy. */
export type HealthResult = void | boolean | string;

/** Error of an SDK call. `code` is machine-readable (e.g. not_found, permission_denied). */
export class SdkError extends Error {
  override name = "SdkError";
  constructor(readonly code: string, message?: string) {
    super(message ? `${code}: ${message}` : code);
  }
}

type Pending = { resolve: (p: unknown) => void; reject: (e: Error) => void; timer: ReturnType<typeof setTimeout> };
type Handler = (payload: unknown) => void;

export class Transport {
  #started = false;
  #nextId = 1;
  #pending = new Map<number, Pending>();
  #handlers = new Map<string, Set<Handler>>();
  #keep = 0;
  #reader: ReadHandle | undefined;
  #refed = true;
  #dec = new FrameDecoder();
  #stdoutLine = "";
  #health: (() => HealthResult | Promise<HealthResult>) | undefined;

  /** Name and parameters of the script (passed by tsbox-init in argv, not secret). */
  readonly script: { readonly name: string; readonly params: unknown };

  constructor() {
    let params: unknown = undefined;
    try {
      params = host.args[1] ? JSON.parse(host.args[1]) : undefined;
    } catch { /* invalid parameters: undefined */ }
    this.script = Object.freeze({ name: host.args[0] ?? "", params });
  }

  start(): void {
    if (this.#started) return;
    this.#started = true;
    this.#redirectConsole();
    this.#redirectStdout();
    host.onUncaught((kind, err) => {
      host.setExitCode(1);
      this.log(
        "error",
        (kind === "rejection" ? "Uncaught (in promise) " : "Uncaught ") + formatError(err) + missingHint(err),
      );
    });
    // Heartbeat: if it stops, the event loop is blocked (watchdog in tsbox-init).
    host.unrefTimer(setInterval(() => this.send({ t: "alive" }), ALIVE_INTERVAL_MS));
    host.unrefTimer(setInterval(() => {
      const m = host.memoryUsage();
      this.send({ t: "stats", p: { heapUsed: m.heapUsed, heapTotal: m.heapTotal, external: m.external } });
    }, STATS_INTERVAL_MS));
    this.send({ t: "alive" });
    this.#readLoop();
  }

  send(f: Frame): void {
    host.write(encodeFrame(f));
  }

  log(level: "debug" | "info" | "warn" | "error", msg: string): void {
    this.send({ t: "log", level, msg: msg.length > MAX_LOG ? msg.slice(0, MAX_LOG) : msg });
  }

  ready(): void {
    this.send({ t: "ready" });
  }

  health(fn: () => HealthResult | Promise<HealthResult>): () => void {
    const first = !this.#health;
    this.#health = fn;
    if (first) this.send({ t: "health" }); // without id: a handler exists, the host starts checking
    return () => {
      if (this.#health === fn) this.#health = undefined;
    };
  }

  async #probe(id: number): Promise<void> {
    const fn = this.#health;
    let p: { status: string; msg?: string };
    if (!fn) {
      p = { status: "none" };
    } else {
      try {
        const r = await fn();
        if (r === undefined || r === true) p = { status: "ok" };
        else if (r === false) p = { status: "fail", msg: "health() returned false" };
        else p = { status: "fail", msg: String(r) };
      } catch (e) {
        p = { status: "fail", msg: e instanceof Error ? `${e.name}: ${e.message}` : formatError(e) };
      }
    }
    if (p.msg && p.msg.length > MAX_HEALTH_MSG) p.msg = p.msg.slice(0, MAX_HEALTH_MSG);
    this.send({ t: "health", id, p });
  }

  call(sdk: string, m: string, p?: unknown, timeoutMs = CALL_TIMEOUT_MS): Promise<unknown> {
    const id = this.#nextId++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.#pending.delete(id);
        this.#sync();
        reject(new SdkError("timeout", `${sdk}.${m} after ${timeoutMs} ms`));
      }, timeoutMs);
      host.unrefTimer(timer);
      this.#pending.set(id, { resolve, reject, timer });
      this.#sync();
      this.send({ t: "call", id, sdk, m, p });
    });
  }

  on(sdk: string, event: string, fn: Handler): () => void {
    const key = `${sdk}:${event}`;
    let set = this.#handlers.get(key);
    if (!set) {
      set = new Set();
      this.#handlers.set(key, set);
      this.send({ t: "sub", sdk, events: [event] });
    }
    set.add(fn);
    this.#sync();
    return () => {
      if (!set.delete(fn) || set.size > 0) return;
      this.#handlers.delete(key);
      this.send({ t: "unsub", sdk, events: [event] });
      this.#sync();
    };
  }

  keepAlive(): () => void {
    this.#keep++;
    this.#sync();
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.#keep--;
      this.#sync();
    };
  }

  #need(): boolean {
    return this.#pending.size > 0 || this.#handlers.size > 0 || this.#keep > 0;
  }

  /** Keeps the event loop alive via stdin exactly when something expects a message. */
  #sync(): void {
    if (!this.#reader) return;
    const want = this.#need();
    if (want && !this.#refed) this.#reader.ref();
    if (!want && this.#refed) this.#reader.unref();
    this.#refed = want;
  }

  #readLoop(): void {
    this.#reader = host.startRead((b) => {
      if (!b) host.exit(host.getExitCode()); // init closed stdin
      let frames: Frame[];
      try {
        frames = this.#dec.push(b);
      } catch (e) {
        this.log("error", "tsbox: protocol error from init: " + formatError(e));
        host.exit(70);
      }
      for (const f of frames) this.#handle(f);
    }, (e) => {
      this.log("error", "tsbox: stdin: " + formatError(e));
      host.exit(70);
    });
    this.#refed = true;
    this.#sync();
  }

  #handle(f: Frame): void {
    if (f.t === "ret") {
      const p = this.#pending.get(f.id ?? 0);
      if (!p) return;
      clearTimeout(p.timer);
      this.#pending.delete(f.id ?? 0);
      this.#sync();
      if (f.err) p.reject(new SdkError(f.err.code, f.err.msg));
      else p.resolve(f.p);
      return;
    }
    if (f.t === "health_probe") {
      void this.#probe(f.id ?? 0);
      return;
    }
    if (f.t === "event") {
      for (const fn of this.#handlers.get(`${f.sdk}:${f.name}`) ?? []) {
        try {
          fn(f.p);
        } catch (e) {
          this.log("error", `error in the handler for ${f.sdk}:${f.name}: ${formatError(e)}`);
        }
      }
    }
  }

  #redirectConsole(): void {
    const levels = { log: "info", info: "info", debug: "debug", warn: "warn", error: "error" } as const;
    for (const [fn, level] of Object.entries(levels)) {
      (console as unknown as Record<string, unknown>)[fn] = (...args: unknown[]) =>
        this.log(level, args.map((a) => typeof a === "string" ? a : host.inspect(a, 4)).join(" "));
    }
  }

  /** Deno.stdout (and therefore node:process.stdout) ends up in the log line by line instead of in the protocol. */
  #redirectStdout(): void {
    const dec = new TextDecoder();
    const sink = (b: Uint8Array): number => {
      this.#stdoutLine += dec.decode(b, { stream: true });
      let i: number;
      while ((i = this.#stdoutLine.indexOf("\n")) >= 0) {
        this.log("info", this.#stdoutLine.slice(0, i));
        this.#stdoutLine = this.#stdoutLine.slice(i + 1);
      }
      if (this.#stdoutLine.length > MAX_LOG) {
        this.log("info", this.#stdoutLine);
        this.#stdoutLine = "";
      }
      return b.length;
    };
    host.redirectStdout(sink);
    host.onUnload(() => {
      if (this.#stdoutLine) this.log("info", this.#stdoutLine);
    });
  }
}

export function formatError(e: unknown): string {
  if (e instanceof Error) return e.stack ?? `${e.name}: ${e.message}`;
  return typeof e === "string" ? e : host.inspect(e, 4);
}

/** The only instance per script process. */
export const transport: Transport = new Transport();

/**
 * Web platform features some runtimes lack (quickjs has no Intl, Temporal,
 * CompressionStream/DecompressionStream, Atomics). Feature detection keeps working (the globals stay
 * undefined); only an uncaught error that comes from using one gets a hint about the box's runtime.
 */
const OPTIONAL_FEATURES = [
  "Intl",
  "Temporal",
  "CompressionStream",
  "DecompressionStream",
  "Atomics.waitAsync",
  "Atomics",
];

function featureMissing(name: string): boolean {
  // deno-lint-ignore no-explicit-any
  const g = globalThis as any;
  if (name === "Atomics.waitAsync") return typeof g.Atomics?.waitAsync !== "function";
  return typeof g[name] === "undefined";
}

/** Hint appended to an uncaught error caused by a feature the runtime does not have ("" otherwise). */
export function missingHint(e: unknown): string {
  let text = "";
  try {
    text = e instanceof Error ? `${e.name}: ${e.message}\n${e.stack ?? ""}` : String(e);
  } catch { /* exotic error object */ }
  for (const name of OPTIONAL_FEATURES) {
    const short = name.slice(name.lastIndexOf(".") + 1);
    if (!featureMissing(name) || !text.includes(short)) continue;
    return `\ntsbox: ${name} is not available in the JavaScript runtime of this box (${host.name}). ` +
      "Start the box with a runtime that has it (e.g. tsbox run --runtime v8; tsbox doctor lists the runtimes).";
  }
  return "";
}
