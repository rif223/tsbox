/**
 * Runtime abstraction of @tsbox/core (rtbench). Everything the script side needs from the JavaScript runtime
 * goes through `host`. A runtime other than Deno defines `globalThis.__tsboxHost` (an object implementing
 * `TsboxHost`) BEFORE the artifact is evaluated (preload, injected global, snapshot). Without it the Deno
 * implementation below is used, so the unchanged Deno path keeps working.
 *
 * Contract details: rtbench/CONTRACT.md.
 * @module
 */

/** Handle of the stdin reader: while referenced it keeps the process alive. */
export interface ReadHandle {
  ref(): void;
  unref(): void;
}

export interface TsboxHost {
  /** Runtime name and version, e.g. "deno 2.9.6" (reported once in a log line at debug level). */
  readonly name: string;
  /** [scriptName, paramsJSON?] as passed by tsbox-init. */
  readonly args: readonly string[];
  /** Writes all bytes synchronously to fd 1 (the protocol channel). Must not be reachable by the script. */
  write(b: Uint8Array): void;
  /**
   * Starts reading fd 0. onData gets every chunk, `null` at EOF. Returns a handle; the reader starts
   * referenced. Called exactly once.
   */
  startRead(onData: (b: Uint8Array | null) => void, onError: (e: unknown) => void): ReadHandle;
  /** Ends the process at once with the code. */
  exit(code: number): never;
  /** Exit code used when the event loop runs empty. */
  setExitCode(code: number): void;
  getExitCode(): number;
  /** Timer that must not keep the process alive. */
  unrefTimer(id: unknown): void;
  /** Heap statistics in bytes (0 where unknown). */
  memoryUsage(): { heapUsed: number; heapTotal: number; external: number };
  /** Human readable form of a value (console.log). */
  inspect(v: unknown, depth: number): string;
  /** Uncaught exceptions and unhandled rejections: fn gets the error; the host must not print it itself. */
  onUncaught(fn: (kind: "error" | "rejection", err: unknown) => void): void;
  /** Called with a sink for every way script code could write to the real stdout (Deno.stdout, process.stdout). */
  redirectStdout(sink: (b: Uint8Array) => number): void;
  /** fn runs once when the process ends regularly. */
  onUnload(fn: () => void): void;
}

interface DenoCore {
  read(rid: number, buf: Uint8Array): Promise<number>;
  refOpPromise(p: Promise<unknown>): void;
  unrefOpPromise(p: Promise<unknown>): void;
}

function denoHost(): TsboxHost {
  // deno-lint-ignore no-explicit-any
  const D = (globalThis as any).Deno;
  const d = D;
  const c = d[d.internal]?.core;
  const core: DenoCore | undefined = c && typeof c.read === "function" && typeof c.unrefOpPromise === "function"
    ? c
    : undefined;
  // Captured before any script code runs.
  const rawWrite: (p: Uint8Array) => number = D.stdout.writeSync.bind(D.stdout);
  return {
    name: `deno ${D.version?.deno ?? "?"}`,
    args: D.args,
    write(b) {
      let off = 0;
      while (off < b.length) off += rawWrite(b.subarray(off));
    },
    startRead(onData, onError) {
      let op: Promise<number> | undefined;
      let want = true;
      let refed = false;
      const sync = () => {
        if (!core || !op) return;
        if (want && !refed) core.refOpPromise(op);
        if (!want && refed) core.unrefOpPromise(op);
        refed = want;
      };
      const buf = new Uint8Array(64 << 10);
      (async () => {
        for (;;) {
          let n: number | null;
          try {
            if (core) {
              op = core.read(0, buf);
              refed = true;
              sync();
              n = await op;
              op = undefined;
            } else {
              n = await D.stdin.read(buf);
            }
          } catch (e) {
            onError(e);
            return;
          }
          if (!n) {
            onData(null);
            return;
          }
          onData(buf.slice(0, n));
        }
      })();
      return {
        ref() {
          want = true;
          sync();
        },
        unref() {
          want = false;
          sync();
        },
      };
    },
    exit(code): never {
      D.exit(code);
      throw new Error("unreachable");
    },
    setExitCode(code) {
      D.exitCode = code;
    },
    getExitCode: () => D.exitCode,
    unrefTimer: (id) => D.unrefTimer(id),
    memoryUsage() {
      const m = D.memoryUsage();
      return { heapUsed: m.heapUsed, heapTotal: m.heapTotal, external: m.external };
    },
    inspect: (v, depth) => D.inspect(v, { depth }),
    onUncaught(fn) {
      globalThis.addEventListener("unhandledrejection", (e) => {
        e.preventDefault();
        fn("rejection", e.reason);
      });
      globalThis.addEventListener("error", (e) => {
        e.preventDefault();
        fn("error", e.error ?? e.message);
      });
    },
    redirectStdout(sink) {
      const def = (k: string, v: PropertyDescriptor) => Object.defineProperty(D.stdout, k, v);
      def("writeSync", { value: sink });
      def("write", { value: (b: Uint8Array) => Promise.resolve(sink(b)) });
      def("writable", { get: () => new WritableStream<Uint8Array>({ write: (b) => void sink(b) }) });
    },
    onUnload(fn) {
      globalThis.addEventListener("unload", fn);
    },
  };
}

function pickHost(): TsboxHost {
  // deno-lint-ignore no-explicit-any
  const g = globalThis as any;
  const h = g.__tsboxHost as TsboxHost | undefined;
  if (h) {
    // Hide the host object from script code: only @tsbox/core holds it.
    try {
      delete g.__tsboxHost;
    } catch { /* non-configurable: the runtime is responsible */ }
    return h;
  }
  if (g.Deno) return denoHost();
  throw new Error("tsbox: no runtime host (globalThis.__tsboxHost missing)");
}

/** The runtime of this process. */
export const host: TsboxHost = pickHost();
