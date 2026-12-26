// tsbox-js runtime, part 1: host object, timers, console, inspect, encoding, crypto, events, abort, structuredClone.
// Concatenated by build.sh into: (function (native, config) { "use strict"; <parts> return api; })
// `native` (C functions of tsbox-js.c) only lives in this closure; script code never sees it.

const G = globalThis;
const ObjectDefineProperty = Object.defineProperty;
const ObjectFreeze = Object.freeze;
const nativeNow = native.now;
// captured before script code runs: callbacks of @tsbox/core (heartbeat timers, listeners) must not pass
// through a script-replaceable Function.prototype.apply/call
const ReflectApply = Reflect.apply;
const MapProto = Map.prototype;
const MapGet = MapProto.get, MapSet = MapProto.set, MapDelete = MapProto.delete;
const mapGet = (m, k) => ReflectApply(MapGet, m, [k]);
const mapSet = (m, k, v) => ReflectApply(MapSet, m, [k, v]);
const mapDelete = (m, k) => ReflectApply(MapDelete, m, [k]);

function defineValue(obj, name, value) {
  ObjectDefineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
}
// A global created on first access (keeps the startup cost of rarely used APIs at ~0).
function defineLazy(names, factory) {
  let mod;
  const load = () => (mod ??= factory());
  for (const name of names) {
    ObjectDefineProperty(G, name, {
      configurable: true,
      enumerable: false,
      get() {
        const v = load()[name];
        defineValue(G, name, v);
        return v;
      },
      set(v) {
        defineValue(G, name, v);
      },
    });
  }
}

// ------------------------------------------------------------------ errors / uncaught
let uncaughtFn = null;
let exitCode = 0;
const unloadFns = Object.setPrototypeOf([], null);
let unloaded = false;

// V8/Deno-style Error#stack: "Name: message\n    at ..." (QuickJS keeps only the frames). @tsbox/core and many
// libraries print e.stack alone, which would otherwise drop the message. Lazy: computed on read, nothing extra
// is done when an Error is created.
{
  const sd = Object.getOwnPropertyDescriptor(Error.prototype, "stack");
  const errToString = Error.prototype.toString;
  if (sd && typeof sd.get === "function") {
    const get0 = sd.get;
    Object.defineProperty(Error.prototype, "stack", {
      get() {
        const st = ReflectApply(get0, this, []);
        if (typeof st !== "string") return st;
        let head;
        try {
          head = ReflectApply(errToString, this, []);
        } catch {
          return st;
        }
        const frames = st.endsWith("\n") ? st.slice(0, -1) : st;
        return frames.startsWith(head) ? frames : frames ? head + "\n" + frames : head;
      },
      set: sd.set,
      configurable: true,
      enumerable: false,
    });
  }
}

function errText(e) {
  try {
    if (e instanceof Error) {
      const head = `${e.name}: ${e.message}`;
      const st = typeof e.stack === "string" ? e.stack : "";
      return st.startsWith(head) || st.startsWith(e.name) ? st : st ? `${head}\n${st}` : head;
    }
    return typeof e === "string" ? e : inspect(e, { depth: 4 });
  } catch {
    return "<error>";
  }
}

// Reports an exception the way an uncaught one is reported (used for listener errors and reportError).
function reportException(e) {
  if (uncaughtFn) {
    uncaughtFn("error", e);
    return;
  }
  native.writeErr(`Uncaught ${errText(e)}\n`);
  native.exit(1);
}

function runUnload() {
  if (unloaded) return;
  unloaded = true;
  try {
    globalTarget.dispatchEvent(new Event("unload"));
  } catch (e) {
    reportException(e);
  }
  for (let i = 0; i < unloadFns.length; i++) {
    try {
      const fn = unloadFns[i];
      fn();
    } catch (e) {
      reportException(e);
    }
  }
}

// ------------------------------------------------------------------ timers
const timerMap = new Map(); // id -> timer record; accessed only through captured Map methods
// binary min-heap; only index access, and no prototype: a script-defined Array.prototype[i] setter or method
// never sees a timer record (which holds callbacks of @tsbox/core)
const heap = Object.setPrototypeOf([], null);
let timerSeq = 0;
let nextTimerId = 1;
let refCount = 0;

const hless = (a, b) => a.at < b.at || (a.at === b.at && a.seq < b.seq);
function hswap(i, j) {
  const t = heap[i];
  heap[i] = heap[j];
  heap[j] = t;
}
function hpush(t) {
  let i = heap.length;
  heap[i] = t;
  while (i > 0) {
    const p = (i - 1) >> 1;
    if (!hless(heap[i], heap[p])) break;
    hswap(i, p);
    i = p;
  }
}
function hpop() {
  const top = heap[0];
  const n = heap.length - 1;
  const last = heap[n];
  heap.length = n;
  if (n > 0) {
    heap[0] = last;
    let i = 0;
    for (;;) {
      const l = 2 * i + 1, r = l + 1;
      let m = i;
      if (l < n && hless(heap[l], heap[m])) m = l;
      if (r < n && hless(heap[r], heap[m])) m = r;
      if (m === i) break;
      hswap(i, m);
      i = m;
    }
  }
  return top;
}
function timerState() {
  while (heap.length && !heap[0].live) hpop();
  native.timerState(heap.length ? heap[0].at : -1, refCount);
}
function addTimer(cb, ms, args, repeat) {
  if (typeof cb !== "function") throw new TypeError("tsbox-js: the timer callback must be a function");
  ms = Number(ms);
  if (!(ms >= 0)) ms = 0;
  if (ms > 2147483647) ms = 1;
  if (repeat && ms < 1) ms = 1;
  const id = nextTimerId++;
  const t = { __proto__: null, id, cb, args, ms, repeat, at: nativeNow() + ms, seq: timerSeq++, live: true, ref: true };
  mapSet(timerMap, id, t);
  refCount++;
  hpush(t);
  timerState();
  return id;
}
const timerOf = (id) => mapGet(timerMap, typeof id === "number" ? id : Number(id));
function clearTimer(id) {
  const t = timerOf(id);
  if (!t) return;
  t.live = false;
  mapDelete(timerMap, t.id);
  if (t.ref) refCount--;
  timerState();
}
function unrefTimer(id) {
  const t = timerOf(id);
  if (t && t.ref) {
    t.ref = false;
    refCount--;
    timerState();
  }
}
function refTimer(id) {
  const t = timerOf(id);
  if (t && !t.ref) {
    t.ref = true;
    refCount++;
    timerState();
  }
}
// Called by the event loop: runs the earliest due timer (one macrotask). false: nothing due.
function fireTimer(now) {
  while (heap.length && !heap[0].live) hpop();
  const t = heap[0];
  if (!t || t.at > now) {
    timerState();
    return false;
  }
  hpop();
  if (t.repeat) {
    t.at = now + t.ms;
    t.seq = timerSeq++;
    hpush(t);
  } else {
    t.live = false;
    mapDelete(timerMap, t.id);
    if (t.ref) refCount--;
  }
  timerState();
  ReflectApply(t.cb, G, t.args);
  return true;
}

defineValue(G, "setTimeout", function setTimeout(cb, ms = 0, ...args) {
  return addTimer(cb, ms, args, false);
});
defineValue(G, "setInterval", function setInterval(cb, ms = 0, ...args) {
  return addTimer(cb, ms, args, true);
});
defineValue(G, "clearTimeout", function clearTimeout(id) {
  clearTimer(id);
});
defineValue(G, "clearInterval", function clearInterval(id) {
  clearTimer(id);
});

// ------------------------------------------------------------------ performance (coarsened clock)
{
  const res = +config.timerRes || 0;
  const origin = nativeNow();
  const timeOrigin = Date.now();
  const now = res > 0 ? () => Math.floor((nativeNow() - origin) / res) * res : () => nativeNow() - origin;
  // QuickJS-ng's performance.now/timeOrigin are non-configurable: replace the whole object (coarsened clock)
  const now_ = now;
  const perf = {};
  ObjectDefineProperty(perf, "now", { value: function now() { return now_(); }, writable: true, configurable: true, enumerable: true });
  ObjectDefineProperty(perf, "timeOrigin", { value: timeOrigin, writable: false, configurable: true, enumerable: true });
  ObjectDefineProperty(perf, Symbol.toStringTag, { value: "Performance", configurable: true });
  const marks = new Map();
  defineValue(perf, "mark", function mark(name) {
    const e = { name: String(name), entryType: "mark", startTime: now_(), duration: 0 };
    marks.set(e.name, e);
    return e;
  });
  defineValue(perf, "measure", function measure(name, start, end) {
    const s = typeof start === "string" ? marks.get(start)?.startTime ?? 0 : 0;
    const e = typeof end === "string" ? marks.get(end)?.startTime ?? now_() : now_();
    return { name: String(name), entryType: "measure", startTime: s, duration: e - s };
  });
  defineValue(perf, "clearMarks", (name) => (name === undefined ? marks.clear() : marks.delete(String(name))));
  defineValue(perf, "toJSON", () => ({ timeOrigin }));
  defineValue(G, "performance", perf);
}

// ------------------------------------------------------------------ inspect (console.log formatting)
const typedArrayProto = Object.getPrototypeOf(Uint8Array.prototype);
const getTypedArrayTag = Object.getOwnPropertyDescriptor(typedArrayProto, Symbol.toStringTag).get;
const ErrorProto = Error.prototype;
const identRe = /^[A-Za-z_$][\w$]*$/;

function quote(s) {
  const q = s.includes("\"") && !s.includes("'") ? "'" : "\"";
  let out = q;
  for (const ch of s) {
    const c = ch.codePointAt(0);
    if (ch === q || ch === "\\") out += "\\" + ch;
    else if (ch === "\n") out += "\\n";
    else if (ch === "\r") out += "\\r";
    else if (ch === "\t") out += "\\t";
    else if (c < 0x20 || c === 0x7f) out += "\\x" + c.toString(16).padStart(2, "0");
    else out += ch;
  }
  return out + q;
}
function fmtKey(k) {
  if (typeof k === "symbol") return `[${String(k)}]`;
  return identRe.test(k) ? k : quote(k);
}
function ctorName(o) {
  let p = o;
  for (let i = 0; i < 64 && p; i++) {
    const d = Object.getOwnPropertyDescriptor(p, "constructor");
    if (d && typeof d.value === "function" && d.value.name) return d.value.name;
    p = Object.getPrototypeOf(p);
  }
  return null;
}
function fnLabel(f) {
  let src = "";
  try {
    src = Function.prototype.toString.call(f);
  } catch { /* revoked proxy etc. */ }
  const name = f.name ? `: ${f.name}` : " (anonymous)";
  if (src.startsWith("class")) return `[class ${f.name || "(anonymous)"}]`;
  const tag = f[Symbol.toStringTag];
  const kind = tag === "AsyncFunction" ? "AsyncFunction" : tag === "GeneratorFunction" ? "GeneratorFunction"
    : tag === "AsyncGeneratorFunction" ? "AsyncGeneratorFunction" : "Function";
  return `[${kind}${name}]`;
}

function inspect(value, opts) {
  const depth = opts?.depth ?? 4;
  const ctx = { seen: [], circ: new Map() };
  return fmt(value, depth, ctx, false, 0);
}

function fmt(v, depth, ctx, nested, level) {
  switch (typeof v) {
    case "string":
      return nested ? quote(v) : v;
    case "number":
      return Object.is(v, -0) ? "-0" : String(v);
    case "bigint":
      return `${v}n`;
    case "symbol":
      return String(v);
    case "undefined":
      return "undefined";
    case "boolean":
      return String(v);
    case "function":
    case "object":
      break;
    default:
      return String(v);
  }
  if (v === null) return "null";
  if (native.isProxy(v)) {
    const t = native.proxyTarget(v);
    return t === null ? "[Proxy (revoked)]" : fmt(t, depth, ctx, nested, level);
  }
  if (ctx.seen.includes(v)) {
    let id = ctx.circ.get(v);
    if (!id) ctx.circ.set(v, (id = ctx.circ.size + 1));
    return `[Circular *${id}]`;
  }
  ctx.seen.push(v);
  try {
    let s = fmtObject(v, depth, ctx, level);
    const id = ctx.circ.get(v);
    if (id) s = `<ref *${id}> ${s}`;
    return s;
  } finally {
    ctx.seen.pop();
  }
}

function ownEntries(o, skipIndices) {
  const out = [];
  for (const k of Reflect.ownKeys(o)) {
    if (skipIndices && typeof k === "string" && /^(0|[1-9]\d*)$/.test(k)) continue;
    const d = Reflect.getOwnPropertyDescriptor(o, k);
    if (!d || !d.enumerable) continue;
    out.push([k, d]);
  }
  return out;
}
function fmtProp(k, d, depth, ctx, level) {
  let val;
  if ("value" in d) val = fmt(d.value, depth - 1, ctx, true, level + 1);
  else val = d.get && d.set ? "[Getter/Setter]" : d.get ? "[Getter]" : "[Setter]";
  return `${fmtKey(k)}: ${val}`;
}
function wrap(prefix, items, open, close, level) {
  if (!items.length) return prefix ? `${prefix}${open}${close}` : `${open}${close}`;
  const total = items.reduce((n, s) => n + s.length + 2, prefix.length);
  const p = prefix ? prefix : "";
  if (total <= 72 && !items.some((s) => s.includes("\n"))) return `${p}${open} ${items.join(", ")} ${close}`;
  const ind = "  ".repeat(level + 1);
  return `${p}${open}\n${ind}${items.join(`,\n${ind}`)}\n${"  ".repeat(level)}${close}`;
}

function fmtObject(o, depth, ctx, level) {
  if (typeof o === "function") {
    const label = fnLabel(o);
    const props = ownEntries(o, false).filter(([k]) => k !== "prototype");
    if (!props.length) return label;
    if (depth < 0) return label;
    return wrap(label + " ", props.map(([k, d]) => fmtProp(k, d, depth, ctx, level)), "{", "}", level);
  }
  // errors
  if (o instanceof Error || Object.prototype.toString.call(o) === "[object Error]") {
    let s = errText(o);
    if (level > 0) s = `[${s.split("\n")[0]}]`;
    if (o.cause !== undefined && level === 0) s += `\nCaused by ${fmt(o.cause, depth - 1, ctx, false, level)}`;
    return s;
  }
  const tag = Object.prototype.toString.call(o).slice(8, -1);
  const name = ctorName(o);
  if (Array.isArray(o)) {
    if (depth < 0) return "[Array]";
    const items = [];
    const n = o.length;
    let holes = 0;
    const limit = Math.min(n, 100);
    for (let i = 0; i < limit; i++) {
      const d = Reflect.getOwnPropertyDescriptor(o, String(i));
      if (!d) {
        holes++;
        continue;
      }
      if (holes) items.push(`<${holes} empty item${holes > 1 ? "s" : ""}>`), (holes = 0);
      items.push("value" in d ? fmt(d.value, depth - 1, ctx, true, level + 1) : "[Getter]");
    }
    if (holes) items.push(`<${holes} empty item${holes > 1 ? "s" : ""}>`);
    if (n > limit) items.push(`... ${n - limit} more item${n - limit > 1 ? "s" : ""}`);
    for (const [k, d] of ownEntries(o, true)) if (k !== "length") items.push(fmtProp(k, d, depth, ctx, level));
    return wrap(name && name !== "Array" ? `${name}(${n}) ` : "", items, "[", "]", level);
  }
  const taTag = ArrayBuffer.isView(o) && !(o instanceof DataView) ? getTypedArrayTag.call(o) : undefined;
  if (taTag) {
    if (depth < 0) return `[${taTag}]`;
    const n = o.length;
    const items = [];
    for (let i = 0; i < Math.min(n, 100); i++) items.push(fmt(o[i], 0, ctx, true, level + 1));
    if (n > 100) items.push(`... ${n - 100} more items`);
    return wrap(`${taTag}(${n}) `, items, "[", "]", level);
  }
  if (o instanceof ArrayBuffer) {
    const b = new Uint8Array(o, 0, Math.min(o.byteLength, 50));
    const hex = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join(" ") + (o.byteLength > 50 ? ` ... ${o.byteLength - 50} more bytes` : "");
    return `ArrayBuffer { [Uint8Contents]: <${hex}>, byteLength: ${o.byteLength} }`;
  }
  if (o instanceof DataView) return `DataView { byteLength: ${o.byteLength}, byteOffset: ${o.byteOffset}, buffer: [ArrayBuffer] }`;
  if (o instanceof Date) return Number.isNaN(o.getTime()) ? "Invalid Date" : o.toISOString();
  if (o instanceof RegExp) return RegExp.prototype.toString.call(o);
  if (o instanceof Promise) {
    const [st, res] = native.promiseState(o);
    const inner = st === 0 ? "<pending>" : st === 2 ? `<rejected> ${fmt(res, depth - 1, ctx, true, level + 1)}` : fmt(res, depth - 1, ctx, true, level + 1);
    return `Promise { ${inner} }`;
  }
  if (o instanceof WeakMap) return "WeakMap { <items unknown> }";
  if (o instanceof WeakSet) return "WeakSet { <items unknown> }";
  if (typeof WeakRef === "function" && o instanceof WeakRef) return "WeakRef { <target> }";
  if (o instanceof Map) {
    if (depth < 0) return "[Map]";
    const items = [];
    for (const [k, val] of Map.prototype.entries.call(o)) {
      if (items.length >= 100) {
        items.push("...");
        break;
      }
      items.push(`${fmt(k, depth - 1, ctx, true, level + 1)} => ${fmt(val, depth - 1, ctx, true, level + 1)}`);
    }
    return wrap(`${name && name !== "Map" ? name : "Map"}(${o.size}) `, items, "{", "}", level);
  }
  if (o instanceof Set) {
    if (depth < 0) return "[Set]";
    const items = [];
    for (const val of Set.prototype.values.call(o)) {
      if (items.length >= 100) {
        items.push("...");
        break;
      }
      items.push(fmt(val, depth - 1, ctx, true, level + 1));
    }
    return wrap(`${name && name !== "Set" ? name : "Set"}(${o.size}) `, items, "{", "}", level);
  }
  if (tag === "Number" || tag === "String" || tag === "Boolean" || tag === "BigInt" || tag === "Symbol") {
    try {
      const prim = { Number, String, Boolean, BigInt, Symbol }[tag].prototype.valueOf.call(o);
      return `[${tag}: ${fmt(prim, 0, ctx, true, level)}]`;
    } catch { /* not a boxed primitive */ }
  }
  if (tag === "Arguments") {
    return wrap("[Arguments] ", Array.from(o, (x) => fmt(x, depth - 1, ctx, true, level + 1)), "[", "]", level);
  }
  // plain / class instances
  const proto = Object.getPrototypeOf(o);
  let prefix = "";
  if (proto === null) prefix = "[Object: null prototype] ";
  else if (name && name !== "Object") prefix = `${name} `;
  else if (tag !== "Object") prefix = `Object [${tag}] `;
  const strTag = o[Symbol.toStringTag];
  if (typeof strTag === "string" && name && strTag !== name && tag !== "Object") prefix = `${name} [${strTag}] `;
  if (depth < 0) return `[${(prefix.trim() || "Object")}]`;
  const items = ownEntries(o, false).map(([k, d]) => fmtProp(k, d, depth, ctx, level));
  return wrap(prefix, items, "{", "}", level);
}

// printf-style formatting of console arguments (%s %d %i %f %o %O %j %c %%)
function formatArgs(args) {
  let out = "";
  let i = 0;
  if (typeof args[0] === "string" && args[0].includes("%") && args.length > 1) {
    const f = args[0];
    i = 1;
    for (let j = 0; j < f.length; j++) {
      const c = f[j];
      if (c === "%" && j + 1 < f.length) {
        const n = f[j + 1];
        if (n === "%") {
          out += "%";
          j++;
          continue;
        }
        if ("sdifoOjc".includes(n)) {
          j++;
          if (n === "c") {
            i++;
            continue;
          }
          if (i >= args.length) {
            out += "%" + n;
            continue;
          }
          const a = args[i++];
          if (n === "s") out += typeof a === "string" ? a : typeof a === "bigint" ? `${a}n` : fmt(a, 1, { seen: [], circ: new Map() }, false, 0);
          else if (n === "d" || n === "i") out += typeof a === "bigint" ? `${a}n` : String(n === "i" ? Math.trunc(Number(a)) : Number(a));
          else if (n === "f") out += String(Number(a));
          else if (n === "j") out += JSON.stringify(a);
          else out += inspect(a, { depth: 4 });
          continue;
        }
      }
      out += c;
    }
  } else if (args.length) {
    out = typeof args[0] === "string" ? args[0] : inspect(args[0], { depth: 4 });
    i = 1;
  }
  for (; i < args.length; i++) out += " " + (typeof args[i] === "string" ? args[i] : inspect(args[i], { depth: 4 }));
  return out;
}

// ------------------------------------------------------------------ console
{
  let indent = "";
  const counts = new Map();
  const timers = new Map();
  // Before @tsbox/core replaces log/info/... everything goes to stderr: fd 1 belongs to the protocol.
  const raw = (args) => native.writeErr(indent + formatArgs(args).replaceAll("\n", "\n" + indent) + "\n");
  const con = {
    log: (...a) => raw(a),
    info: (...a) => raw(a),
    debug: (...a) => raw(a),
    warn: (...a) => raw(a),
    error: (...a) => raw(a),
    trace: (...a) => {
      const st = (new Error().stack ?? "").split("\n").filter((l) => l.trim().startsWith("at ")).slice(1).join("\n");
      G.console.error("Trace" + (a.length ? ": " + formatArgs(a) : "") + "\n" + st);
    },
    assert: (cond, ...a) => {
      if (!cond) G.console.error(a.length ? "Assertion failed: " + formatArgs(a) : "Assertion failed");
    },
    dir: (o, opts) => G.console.log(inspect(o, { depth: opts?.depth ?? 4 })),
    dirxml: (...a) => G.console.log(...a),
    group: (...a) => {
      if (a.length) G.console.log(indent + formatArgs(a));
      indent += "  ";
    },
    groupCollapsed: (...a) => con.group(...a),
    groupEnd: () => {
      indent = indent.slice(2);
    },
    count: (label = "default") => {
      const n = (counts.get(String(label)) ?? 0) + 1;
      counts.set(String(label), n);
      G.console.log(`${indent}${label}: ${n}`);
    },
    countReset: (label = "default") => counts.delete(String(label)),
    time: (label = "default") => {
      timers.set(String(label), performance.now());
    },
    timeLog: (label = "default", ...a) => {
      const t = timers.get(String(label));
      if (t === undefined) return G.console.warn(`Timer '${label}' does not exist`);
      G.console.log(`${indent}${label}: ${(performance.now() - t).toFixed(3)} ms` + (a.length ? " " + formatArgs(a) : ""));
    },
    timeEnd: (label = "default") => {
      con.timeLog(label);
      timers.delete(String(label));
    },
    table: (data, columns) => {
      if (data === null || typeof data !== "object") return G.console.log(data);
      const rows = [];
      const cols = [];
      const addCol = (c) => cols.includes(c) || cols.push(c);
      let hasValues = false;
      const entries = data instanceof Map ? [...data.entries()] : data instanceof Set ? [...data.values()].map((v, i) => [i, v]) : Object.entries(data);
      for (const [k, v] of entries) {
        const row = { "(idx)": String(k) };
        if (v !== null && typeof v === "object") {
          for (const [ck, cv] of Object.entries(v)) {
            if (columns && !columns.includes(ck)) continue;
            addCol(ck);
            row[ck] = fmt(cv, 0, { seen: [], circ: new Map() }, true, 1);
          }
        } else {
          hasValues = true;
          row["Values"] = fmt(v, 0, { seen: [], circ: new Map() }, true, 1);
        }
        rows.push(row);
      }
      const head = ["(idx)", ...(columns ?? cols), ...(hasValues ? ["Values"] : [])];
      const w = head.map((h) => Math.max(h.length, ...rows.map((r) => (r[h] ?? "").length)) + 2);
      const pad = (s, n) => {
        const l = Math.floor((n - s.length) / 2);
        return " ".repeat(l) + s + " ".repeat(n - s.length - l);
      };
      const line = (l, m, r) => l + w.map((n) => "─".repeat(n)).join(m) + r;
      const out = [line("┌", "┬", "┐"), "│" + head.map((h, i) => pad(h, w[i])).join("│") + "│", line("├", "┼", "┤")];
      for (const r of rows) out.push("│" + head.map((h, i) => pad(r[h] ?? "", w[i])).join("│") + "│");
      out.push(line("└", "┴", "┘"));
      G.console.log(out.join("\n"));
    },
    clear: () => {},
    profile: () => {},
    profileEnd: () => {},
    timeStamp: () => {},
  };
  ObjectDefineProperty(con, Symbol.toStringTag, { value: "console", configurable: true });
  defineValue(G, "console", con);
}

// ------------------------------------------------------------------ DOMException helper
const domErr = (msg, name) => new DOMException(msg, name);

// ------------------------------------------------------------------ Event / EventTarget
let setEventTarget, setEventPhase, isStopped, isImmediateStopped, setTrusted;
class Event {
  #type;
  #bubbles;
  #cancelable;
  #composed;
  #defaultPrevented = false;
  #target = null;
  #current = null;
  #phase = 0;
  #stop = false;
  #stopImm = false;
  #timeStamp = performance.now();
  #trusted = false;
  #inPassive = false;
  constructor(type, init = undefined) {
    if (arguments.length === 0) throw new TypeError("Event: type is required");
    this.#type = String(type);
    this.#bubbles = !!init?.bubbles;
    this.#cancelable = !!init?.cancelable;
    this.#composed = !!init?.composed;
  }
  get type() { return this.#type; }
  get bubbles() { return this.#bubbles; }
  get cancelable() { return this.#cancelable; }
  get composed() { return this.#composed; }
  get defaultPrevented() { return this.#defaultPrevented; }
  get target() { return this.#target; }
  get srcElement() { return this.#target; }
  get currentTarget() { return this.#current; }
  get eventPhase() { return this.#phase; }
  get timeStamp() { return this.#timeStamp; }
  get isTrusted() { return this.#trusted; }
  get returnValue() { return !this.#defaultPrevented; }
  get cancelBubble() { return this.#stop; }
  set cancelBubble(v) { if (v) this.#stop = true; }
  composedPath() { return this.#current ? [this.#current] : []; }
  preventDefault() { if (this.#cancelable && !this.#inPassive) this.#defaultPrevented = true; }
  stopPropagation() { this.#stop = true; }
  stopImmediatePropagation() { this.#stop = this.#stopImm = true; }
  static {
    setEventTarget = (e, t, cur) => { e.#target = t; e.#current = cur; };
    setEventPhase = (e, p, passive) => { e.#phase = p; e.#inPassive = !!passive; };
    isStopped = (e) => e.#stop;
    isImmediateStopped = (e) => e.#stopImm;
    setTrusted = (e) => { e.#trusted = true; };
  }
  static NONE = 0;
  static CAPTURING_PHASE = 1;
  static AT_TARGET = 2;
  static BUBBLING_PHASE = 3;
}
ObjectDefineProperty(Event.prototype, Symbol.toStringTag, { value: "Event", configurable: true });

class CustomEvent extends Event {
  #detail;
  constructor(type, init = undefined) {
    super(type, init);
    this.#detail = init?.detail ?? null;
  }
  get detail() { return this.#detail; }
}
class ErrorEvent extends Event {
  #i;
  constructor(type, init = undefined) {
    super(type, init);
    this.#i = { message: String(init?.message ?? ""), filename: String(init?.filename ?? ""), lineno: init?.lineno ?? 0, colno: init?.colno ?? 0, error: init?.error };
  }
  get message() { return this.#i.message; }
  get filename() { return this.#i.filename; }
  get lineno() { return this.#i.lineno; }
  get colno() { return this.#i.colno; }
  get error() { return this.#i.error; }
}
class PromiseRejectionEvent extends Event {
  #p;
  #r;
  constructor(type, init) {
    super(type, init);
    this.#p = init?.promise;
    this.#r = init?.reason;
  }
  get promise() { return this.#p; }
  get reason() { return this.#r; }
}

class EventTarget {
  #listeners = new Map();
  addEventListener(type, callback, options = undefined) {
    if (callback === null || callback === undefined) return;
    type = String(type);
    const capture = typeof options === "boolean" ? options : !!options?.capture;
    const once = typeof options === "object" && !!options?.once;
    const passive = typeof options === "object" && !!options?.passive;
    const signal = typeof options === "object" ? options?.signal : undefined;
    if (signal?.aborted) return;
    let list = this.#listeners.get(type);
    if (!list) this.#listeners.set(type, (list = []));
    if (list.some((l) => l.callback === callback && l.capture === capture)) return;
    const l = { callback, capture, once, passive, removed: false };
    list.push(l);
    if (signal) signal.addEventListener("abort", () => this.removeEventListener(type, callback, { capture }), { once: true });
  }
  removeEventListener(type, callback, options = undefined) {
    const list = this.#listeners.get(String(type));
    if (!list) return;
    const capture = typeof options === "boolean" ? options : !!options?.capture;
    const i = list.findIndex((l) => l.callback === callback && l.capture === capture);
    if (i >= 0) {
      list[i].removed = true;
      list.splice(i, 1);
    }
  }
  dispatchEvent(event) {
    if (!(event instanceof Event)) throw new TypeError("dispatchEvent: argument is not an Event");
    setEventTarget(event, this, this);
    setEventPhase(event, 2);
    const list = this.#listeners.get(event.type);
    if (list) {
      for (const l of [...list]) {
        if (l.removed) continue;
        if (l.once) this.removeEventListener(event.type, l.callback, { capture: l.capture });
        setEventPhase(event, 2, l.passive);
        try {
          if (typeof l.callback === "function") ReflectApply(l.callback, this, [event]);
          else if (typeof l.callback?.handleEvent === "function") l.callback.handleEvent(event);
        } catch (e) {
          reportException(e);
        }
        if (isImmediateStopped(event)) break;
      }
    }
    setEventPhase(event, 0);
    setEventTarget(event, this, null);
    return !event.defaultPrevented;
  }
}
// on<event> attribute handlers (signal.onabort, port.onmessage, ...)
function defineEventHandler(proto, name, onSet) {
  const handlers = new WeakMap();
  ObjectDefineProperty(proto, "on" + name, {
    configurable: true,
    enumerable: true,
    get() { return handlers.get(this)?.fn ?? null; },
    set(fn) {
      let h = handlers.get(this);
      if (!h) {
        h = { fn: null, listener: (e) => (typeof h.fn === "function" ? ReflectApply(h.fn, this, [e]) : undefined) };
        handlers.set(this, h);
        this.addEventListener(name, h.listener);
      }
      h.fn = typeof fn === "function" ? fn : null;
      onSet?.(this);
    },
  });
}

const globalTarget = new EventTarget();
for (const [k, v] of Object.entries({ Event, CustomEvent, ErrorEvent, PromiseRejectionEvent, EventTarget })) defineValue(G, k, v);
defineValue(G, "addEventListener", (t, cb, o) => globalTarget.addEventListener(t, cb, o));
defineValue(G, "removeEventListener", (t, cb, o) => globalTarget.removeEventListener(t, cb, o));
defineValue(G, "dispatchEvent", (e) => globalTarget.dispatchEvent(e));
defineValue(G, "reportError", function reportError(e) {
  reportException(e);
});
defineValue(G, "self", G);

// ------------------------------------------------------------------ AbortController / AbortSignal
let signalAbort;
let makeSignal;
class AbortSignal extends EventTarget {
  #aborted = false;
  #reason = undefined;
  #deps = [];
  constructor(key) {
    if (key !== makeSignal) throw new TypeError("Illegal constructor");
    super();
  }
  get aborted() { return this.#aborted; }
  get reason() { return this.#reason; }
  throwIfAborted() { if (this.#aborted) throw this.#reason; }
  static {
    signalAbort = (s, reason) => {
      if (s.#aborted) return;
      s.#aborted = true;
      s.#reason = reason === undefined ? domErr("This operation was aborted", "AbortError") : reason;
      const ev = new Event("abort");
      setTrusted(ev);
      s.dispatchEvent(ev);
      for (const d of s.#deps) signalAbort(d, s.#reason);
      s.#deps = [];
    };
    makeSignal = () => new AbortSignal(makeSignal);
  }
  static abort(reason = undefined) {
    const s = makeSignal();
    signalAbort(s, reason);
    return s;
  }
  static timeout(ms) {
    ms = Number(ms);
    if (!(ms >= 0)) throw new TypeError("AbortSignal.timeout: invalid delay");
    const s = makeSignal();
    const id = setTimeout(() => signalAbort(s, domErr("Signal timed out.", "TimeoutError")), ms);
    unrefTimer(id); // like Deno: a timeout signal does not keep the process alive
    return s;
  }
  static any(signals) {
    const s = makeSignal();
    for (const x of signals) {
      if (x.aborted) {
        signalAbort(s, x.reason);
        return s;
      }
    }
    for (const x of signals) x.#deps.push(s);
    return s;
  }
}
defineEventHandler(AbortSignal.prototype, "abort");
class AbortController {
  #signal = makeSignal();
  get signal() { return this.#signal; }
  abort(reason = undefined) { signalAbort(this.#signal, reason); }
}
defineValue(G, "AbortSignal", AbortSignal);
defineValue(G, "AbortController", AbortController);

// ------------------------------------------------------------------ TextEncoder / TextDecoder
function toU8(x, what) {
  if (x === undefined) return new Uint8Array(0);
  if (x instanceof Uint8Array) return x;
  if (x instanceof ArrayBuffer) return new Uint8Array(x);
  if (ArrayBuffer.isView(x)) return new Uint8Array(x.buffer, x.byteOffset, x.byteLength);
  throw new TypeError(`${what ?? "argument"}: expected an ArrayBuffer or ArrayBufferView`);
}
const W1252 = [0x20ac, 0x81, 0x201a, 0x192, 0x201e, 0x2026, 0x2020, 0x2021, 0x2c6, 0x2030, 0x160, 0x2039, 0x152, 0x8d, 0x17d, 0x8f,
  0x90, 0x2018, 0x2019, 0x201c, 0x201d, 0x2022, 0x2013, 0x2014, 0x2dc, 0x2122, 0x161, 0x203a, 0x153, 0x9d, 0x17e, 0x178];
const encLabels = new Map([
  ...["unicode-1-1-utf-8", "unicode11utf8", "unicode20utf8", "utf-8", "utf8", "x-unicode20utf8"].map((l) => [l, "utf-8"]),
  ...["csunicode", "iso-10646-ucs-2", "ucs-2", "unicode", "unicodefeff", "utf-16", "utf-16le"].map((l) => [l, "utf-16le"]),
  ["unicodefffe", "utf-16be"], ["utf-16be", "utf-16be"],
  ...["ansi_x3.4-1968", "ascii", "cp1252", "cp819", "csisolatin1", "ibm819", "iso-8859-1", "iso-ir-100", "iso8859-1", "iso88591",
    "iso_8859-1", "iso_8859-1:1987", "l1", "latin1", "us-ascii", "windows-1252", "x-cp1252"].map((l) => [l, "windows-1252"]),
]);
class TextEncoder {
  get encoding() { return "utf-8"; }
  encode(input = "") { return native.utf8Encode(String(input)); }
  encodeInto(source, dest) {
    if (!(dest instanceof Uint8Array)) throw new TypeError("encodeInto: destination must be a Uint8Array");
    const [read, written] = native.utf8EncodeInto(String(source), dest);
    return { read, written };
  }
}
class TextDecoder {
  #enc;
  #fatal;
  #ignoreBOM;
  #pending = null;
  #bomDone = false;
  constructor(label = "utf-8", options = undefined) {
    const enc = encLabels.get(String(label).trim().toLowerCase());
    if (!enc) throw new RangeError(`The encoding label provided ('${label}') is invalid.`);
    this.#enc = enc;
    this.#fatal = !!options?.fatal;
    this.#ignoreBOM = !!options?.ignoreBOM;
  }
  get encoding() { return this.#enc; }
  get fatal() { return this.#fatal; }
  get ignoreBOM() { return this.#ignoreBOM; }
  decode(input = undefined, options = undefined) {
    let u8 = toU8(input, "TextDecoder.decode");
    const stream = !!options?.stream;
    if (this.#pending) {
      const n = new Uint8Array(this.#pending.length + u8.length);
      n.set(this.#pending);
      n.set(u8, this.#pending.length);
      u8 = n;
      this.#pending = null;
    }
    let s;
    if (this.#enc === "utf-8") {
      const tail = stream ? native.utf8Incomplete(u8) : 0;
      if (tail) {
        this.#pending = u8.slice(u8.length - tail);
        u8 = u8.subarray(0, u8.length - tail);
      }
      s = native.utf8Decode(u8, this.#fatal);
    } else if (this.#enc === "windows-1252") {
      s = "";
      for (let i = 0; i < u8.length; i += 8192) {
        const part = Array.from(u8.subarray(i, i + 8192), (b) => (b >= 0x80 && b < 0xa0 ? W1252[b - 0x80] : b));
        s += String.fromCharCode(...part);
      }
    } else {
      const be = this.#enc === "utf-16be";
      const even = u8.length & ~1;
      if (stream && even < u8.length) this.#pending = u8.slice(even);
      else if (even < u8.length) {
        if (this.#fatal) throw new TypeError("The encoded data was not valid for encoding " + this.#enc);
      }
      const units = [];
      for (let i = 0; i < even; i += 2) units.push(be ? (u8[i] << 8) | u8[i + 1] : u8[i] | (u8[i + 1] << 8));
      s = "";
      for (let i = 0; i < units.length; i += 8192) s += String.fromCharCode(...units.slice(i, i + 8192));
      if (!stream && even < u8.length) s += "�";
      if (!s.isWellFormed()) {
        if (this.#fatal) throw new TypeError("The encoded data was not valid for encoding " + this.#enc);
        s = s.toWellFormed();
      }
    }
    if (!this.#ignoreBOM && !this.#bomDone && s.length) {
      if (s.charCodeAt(0) === 0xfeff) s = s.slice(1);
      this.#bomDone = true;
    }
    if (!stream) {
      this.#bomDone = false;
      this.#pending = null;
    }
    return s;
  }
}
defineValue(G, "TextEncoder", TextEncoder);
defineValue(G, "TextDecoder", TextDecoder);

// ------------------------------------------------------------------ crypto
const digestAlgs = { "SHA-1": [1, 64, 20], "SHA-256": [256, 64, 32], "SHA-384": [384, 128, 48], "SHA-512": [512, 128, 64] };
function normAlg(alg) {
  const name = typeof alg === "string" ? alg : alg?.name;
  if (typeof name !== "string") throw new TypeError("Algorithm: name is required");
  const up = name.toUpperCase();
  const known = ["SHA-1", "SHA-256", "SHA-384", "SHA-512", "HMAC", "PBKDF2", "HKDF"];
  const n = known.find((k) => k === up);
  if (!n) throw domErr(`Unrecognized or unsupported algorithm name: ${name}`, "NotSupportedError");
  return { ...(typeof alg === "object" ? alg : {}), name: n };
}
function hashOf(alg) {
  const h = normAlg(alg?.hash ?? alg);
  if (!digestAlgs[h.name]) throw domErr("Unsupported hash", "NotSupportedError");
  return h.name;
}
function bytesOf(x) {
  const u = toU8(x, "crypto");
  return u.slice();
}
const rawDigest = (hash, u8) => new Uint8Array(native.digest(digestAlgs[hash][0], u8));
function hmac(hash, key, data) {
  const [, bs] = digestAlgs[hash];
  let k = key.length > bs ? rawDigest(hash, key) : key;
  const kp = new Uint8Array(bs);
  kp.set(k);
  const inner = new Uint8Array(bs + data.length);
  const outer = new Uint8Array(bs + digestAlgs[hash][2]);
  for (let i = 0; i < bs; i++) {
    inner[i] = kp[i] ^ 0x36;
    outer[i] = kp[i] ^ 0x5c;
  }
  inner.set(data, bs);
  outer.set(rawDigest(hash, inner), bs);
  return rawDigest(hash, outer);
}
let keyData;
class CryptoKey {
  #i;
  constructor(key, i) {
    if (key !== keyData) throw new TypeError("Illegal constructor");
    this.#i = i;
  }
  get type() { return this.#i.type; }
  get extractable() { return this.#i.extractable; }
  get algorithm() { return { ...this.#i.algorithm }; }
  get usages() { return [...this.#i.usages]; }
  static {
    keyData = (k) => k.#i;
  }
}
const newKey = (i) => new CryptoKey(keyData, i);
const b64url = (u8) => btoa(String.fromCharCode(...u8)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
const unb64url = (s) => Uint8Array.from(atob(s.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));

function checkKey(key, alg, usage) {
  if (!(key instanceof CryptoKey)) throw new TypeError("key is not a CryptoKey");
  const i = keyData(key);
  if (i.algorithm.name !== alg) throw domErr("key algorithm mismatch", "InvalidAccessError");
  if (!i.usages.includes(usage)) throw domErr(`key does not allow ${usage}`, "InvalidAccessError");
  return i;
}
function pbkdf2(hash, pass, salt, iter, bits) {
  const hl = digestAlgs[hash][2];
  const blocks = Math.ceil(bits / 8 / hl);
  const out = new Uint8Array(blocks * hl);
  const s = new Uint8Array(salt.length + 4);
  s.set(salt);
  for (let b = 1; b <= blocks; b++) {
    s[salt.length] = b >>> 24, s[salt.length + 1] = b >>> 16, s[salt.length + 2] = b >>> 8, s[salt.length + 3] = b;
    let u = hmac(hash, pass, s);
    const t = u.slice();
    for (let i = 1; i < iter; i++) {
      u = hmac(hash, pass, u);
      for (let j = 0; j < hl; j++) t[j] ^= u[j];
    }
    out.set(t, (b - 1) * hl);
  }
  return out.slice(0, bits / 8);
}
function hkdf(hash, ikm, salt, info, bits) {
  const hl = digestAlgs[hash][2];
  const prk = hmac(hash, salt.length ? salt : new Uint8Array(hl), ikm);
  const n = Math.ceil(bits / 8 / hl);
  if (n > 255) throw domErr("HKDF: length too large", "OperationError");
  const out = new Uint8Array(n * hl);
  let prev = new Uint8Array(0);
  for (let i = 1; i <= n; i++) {
    const m = new Uint8Array(prev.length + info.length + 1);
    m.set(prev);
    m.set(info, prev.length);
    m[m.length - 1] = i;
    prev = hmac(hash, prk, m);
    out.set(prev, (i - 1) * hl);
  }
  return out.slice(0, bits / 8);
}

class SubtleCrypto {
  constructor(key) {
    if (key !== keyData) throw new TypeError("Illegal constructor");
  }
  async digest(alg, data) {
    const a = normAlg(alg);
    if (!digestAlgs[a.name]) throw domErr("digest: unsupported algorithm", "NotSupportedError");
    return native.digest(digestAlgs[a.name][0], bytesOf(data));
  }
  async importKey(format, data, alg, extractable, usages) {
    const a = normAlg(alg);
    usages = [...usages];
    if (a.name === "HMAC") {
      const hash = hashOf(a.hash);
      let raw;
      if (format === "raw") raw = bytesOf(data);
      else if (format === "jwk") {
        if (data?.kty !== "oct" || typeof data.k !== "string") throw domErr("invalid JWK", "DataError");
        raw = unb64url(data.k);
      } else throw domErr(`format ${format} not supported`, "NotSupportedError");
      if (!raw.length) throw domErr("empty HMAC key", "DataError");
      return newKey({ type: "secret", extractable: !!extractable, algorithm: { name: "HMAC", hash: { name: hash }, length: raw.length * 8 }, usages, raw });
    }
    if (a.name === "PBKDF2" || a.name === "HKDF") {
      if (format !== "raw") throw domErr(`format ${format} not supported`, "NotSupportedError");
      if (extractable) throw new SyntaxError(`${a.name} keys are not extractable`);
      return newKey({ type: "secret", extractable: false, algorithm: { name: a.name }, usages, raw: bytesOf(data) });
    }
    throw domErr(`importKey: ${a.name} not supported`, "NotSupportedError");
  }
  async exportKey(format, key) {
    if (!(key instanceof CryptoKey)) throw new TypeError("key is not a CryptoKey");
    const i = keyData(key);
    if (!i.extractable) throw domErr("key is not extractable", "InvalidAccessError");
    if (format === "raw") return i.raw.slice().buffer;
    if (format === "jwk" && i.algorithm.name === "HMAC") {
      return { kty: "oct", k: b64url(i.raw), alg: "HS" + i.algorithm.hash.name.slice(4), key_ops: [...i.usages], ext: true };
    }
    throw domErr(`format ${format} not supported`, "NotSupportedError");
  }
  async generateKey(alg, extractable, usages) {
    const a = normAlg(alg);
    if (a.name !== "HMAC") throw domErr(`generateKey: ${a.name} not supported`, "NotSupportedError");
    const hash = hashOf(a.hash);
    const bits = a.length ?? digestAlgs[hash][1] * 8;
    const raw = new Uint8Array(Math.ceil(bits / 8));
    native.random(raw);
    return newKey({ type: "secret", extractable: !!extractable, algorithm: { name: "HMAC", hash: { name: hash }, length: bits }, usages: [...usages], raw });
  }
  async sign(alg, key, data) {
    const a = normAlg(alg);
    const i = checkKey(key, a.name, "sign");
    if (a.name !== "HMAC") throw domErr("sign: unsupported", "NotSupportedError");
    return hmac(i.algorithm.hash.name, i.raw, bytesOf(data)).buffer;
  }
  async verify(alg, key, sig, data) {
    const a = normAlg(alg);
    const i = checkKey(key, a.name, "verify");
    if (a.name !== "HMAC") throw domErr("verify: unsupported", "NotSupportedError");
    const want = hmac(i.algorithm.hash.name, i.raw, bytesOf(data));
    const got = bytesOf(sig);
    if (got.length !== want.length) return false;
    let d = 0;
    for (let j = 0; j < want.length; j++) d |= want[j] ^ got[j];
    return d === 0;
  }
  async deriveBits(alg, key, length) {
    const a = normAlg(alg);
    const i = checkKey(key, a.name, "deriveBits");
    if (length === null || length === undefined || length % 8) throw domErr("length must be a multiple of 8", "OperationError");
    if (a.name === "PBKDF2") {
      const it = a.iterations | 0;
      if (it <= 0) throw domErr("iterations must be > 0", "OperationError");
      return pbkdf2(hashOf(a.hash), i.raw, bytesOf(a.salt), it, length).buffer;
    }
    if (a.name === "HKDF") return hkdf(hashOf(a.hash), i.raw, bytesOf(a.salt), bytesOf(a.info), length).buffer;
    throw domErr("deriveBits: unsupported", "NotSupportedError");
  }
  async deriveKey(alg, key, derived, extractable, usages) {
    const a = normAlg(alg);
    const i = keyData(key);
    if (!i?.usages.includes("deriveKey")) throw domErr("key does not allow deriveKey", "InvalidAccessError");
    const d = normAlg(derived);
    if (d.name !== "HMAC") throw domErr("deriveKey: only HMAC keys", "NotSupportedError");
    const hash = hashOf(d.hash);
    const bits = d.length ?? digestAlgs[hash][1] * 8;
    const tmp = newKey({ ...i, usages: ["deriveBits"] });
    const raw = new Uint8Array(await this.deriveBits(a, tmp, bits));
    return newKey({ type: "secret", extractable: !!extractable, algorithm: { name: "HMAC", hash: { name: hash }, length: bits }, usages: [...usages], raw });
  }
  async encrypt() { throw domErr("encrypt: not supported by tsbox-js", "NotSupportedError"); }
  async decrypt() { throw domErr("decrypt: not supported by tsbox-js", "NotSupportedError"); }
  async wrapKey() { throw domErr("wrapKey: not supported by tsbox-js", "NotSupportedError"); }
  async unwrapKey() { throw domErr("unwrapKey: not supported by tsbox-js", "NotSupportedError"); }
}
const intArrays = ["Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array", "Int32Array", "Uint32Array", "BigInt64Array", "BigUint64Array"];
class Crypto {
  #subtle;
  constructor(key) {
    if (key !== keyData) throw new TypeError("Illegal constructor");
    this.#subtle = new SubtleCrypto(keyData);
  }
  get subtle() { return this.#subtle; }
  getRandomValues(ta) {
    if (!ArrayBuffer.isView(ta) || !intArrays.includes(getTypedArrayTag.call(ta))) {
      throw domErr("getRandomValues: an integer TypedArray is required", "TypeMismatchError");
    }
    if (ta.byteLength > 65536) throw domErr("getRandomValues: more than 65536 bytes requested", "QuotaExceededError");
    native.random(new Uint8Array(ta.buffer, ta.byteOffset, ta.byteLength));
    return ta;
  }
  randomUUID() {
    const b = new Uint8Array(16);
    native.random(b);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    const h = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
    return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
  }
}
defineValue(G, "crypto", new Crypto(keyData));
defineValue(G, "Crypto", Crypto);
defineValue(G, "SubtleCrypto", SubtleCrypto);
defineValue(G, "CryptoKey", CryptoKey);

// ------------------------------------------------------------------ structuredClone
let cloneHook = null; // set by rt-web (Blob/File)
function structuredClone(value, options = undefined) {
  const transfer = options?.transfer ?? [];
  const memo = new Map();
  for (const t of transfer) {
    if (!(t instanceof ArrayBuffer)) throw domErr("only ArrayBuffers can be transferred", "DataCloneError");
    if (memo.has(t)) throw domErr("duplicate transferable", "DataCloneError");
    memo.set(t, null);
  }
  const transferred = new Map();
  for (const t of memo.keys()) transferred.set(t, t.transfer());
  memo.clear();
  for (const [o, n] of transferred) memo.set(o, n);
  const err = (what) => domErr(`${what} could not be cloned.`, "DataCloneError");
  const clone = (v) => {
    if (typeof v === "symbol") throw err(String(v));
    if (typeof v === "function") throw err(fnLabel(v));
    if (v === null || typeof v !== "object") return v;
    if (memo.has(v)) return memo.get(v);
    if (native.isProxy(v)) throw err("#<Object>");
    let out;
    const tag = Object.prototype.toString.call(v).slice(8, -1);
    if (v instanceof Date) out = new Date(v.getTime());
    else if (v instanceof RegExp) out = new RegExp(v.source, v.flags);
    else if (v instanceof ArrayBuffer) out = v.slice(0);
    else if (ArrayBuffer.isView(v)) {
      const buf = clone(v.buffer);
      out = v instanceof DataView ? new DataView(buf, v.byteOffset, v.byteLength) : new G[getTypedArrayTag.call(v)](buf, v.byteOffset, v.length);
    } else if (v instanceof Map) {
      out = new Map();
      memo.set(v, out);
      for (const [k, x] of v) out.set(clone(k), clone(x));
      return out;
    } else if (v instanceof Set) {
      out = new Set();
      memo.set(v, out);
      for (const x of v) out.add(clone(x));
      return out;
    } else if (v instanceof Error) {
      const names = ["Error", "EvalError", "RangeError", "ReferenceError", "SyntaxError", "TypeError", "URIError"];
      const name = names.includes(v.name) ? v.name : "Error";
      out = new G[name](v.message);
      memo.set(v, out);
      if (typeof v.stack === "string") defineValue(out, "stack", v.stack);
      if ("cause" in v) defineValue(out, "cause", clone(v.cause));
      return out;
    } else if (tag === "Boolean" || tag === "Number" || tag === "String" || tag === "BigInt") {
      out = Object({ Boolean, Number, String, BigInt }[tag].prototype.valueOf.call(v));
    } else if (cloneHook && (out = cloneHook(v)) !== undefined) {
      // Blob, File
    } else if (Array.isArray(v)) {
      out = new Array(v.length);
      memo.set(v, out);
      for (const k of Object.keys(v)) out[k] = clone(v[k]);
      return out;
    } else if (tag === "Object" || tag === "Arguments" || typeof v[Symbol.toStringTag] === "string") {
      if (v instanceof Promise || v instanceof WeakMap || v instanceof WeakSet || (typeof WeakRef === "function" && v instanceof WeakRef) ||
        v instanceof EventTarget || v instanceof Event || v instanceof CryptoKey) throw err(`#<${ctorName(v) ?? "Object"}>`);
      out = {};
      memo.set(v, out);
      for (const k of Object.keys(v)) out[k] = clone(v[k]);
      return out;
    } else {
      throw err(`#<${ctorName(v) ?? tag}>`);
    }
    memo.set(v, out);
    return out;
  };
  return clone(value);
}
defineValue(G, "structuredClone", structuredClone);

// ------------------------------------------------------------------ misc globals
defineValue(G, "navigator", ObjectFreeze({ userAgent: `tsbox-js (${config.name})`, language: "en-US", languages: ObjectFreeze(["en-US"]), hardwareConcurrency: 1 }));
// Threads do not exist in tsbox-js; SharedArrayBuffer would only widen the surface (Atomics.wait throws anyway).
delete G.SharedArrayBuffer;
