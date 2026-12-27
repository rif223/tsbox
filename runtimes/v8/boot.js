// tsbox-js glue layer. Evaluated once while the startup snapshot is made (or at start without one).
// Gets the native functions N (never reachable from script code: only closures here hold them) and
// returns init(args, version), which runs per process and defines globalThis.__tsboxHost.
// Everything is strict mode: V8 does not hand out strict functions or their receivers through
// Error.prepareStackTrace call sites.
(function (N) {
"use strict";

// ------------------------------------------------------------------------------- primordials
const O = Object;
const { defineProperty, defineProperties, freeze, getPrototypeOf, setPrototypeOf, create,
  getOwnPropertyNames, getOwnPropertySymbols, getOwnPropertyDescriptor, keys: objectKeys, is: objectIs } = O;
const call = Function.prototype.call;
const uncurry = (f) => call.bind(f);
const ArrayIsArray = Array.isArray;
const ArrayPush = uncurry(Array.prototype.push);
const ArrayJoin = uncurry(Array.prototype.join);
const ArraySlice = uncurry(Array.prototype.slice);
const MapGet = uncurry(Map.prototype.get);
const MapSet = uncurry(Map.prototype.set);
const MapDelete = uncurry(Map.prototype.delete);
const MapHas = uncurry(Map.prototype.has);
const ReflectApply = Reflect.apply;
const PromiseResolve = Promise.resolve.bind(Promise);
const PromiseThen = uncurry(Promise.prototype.then);
const StringFromCharCode = String.fromCharCode;
const MathMin = Math.min, MathMax = Math.max, MathFloor = Math.floor;
const SymbolToStringTag = Symbol.toStringTag;
const SymbolIterator = Symbol.iterator;
const SymbolAsyncIterator = Symbol.asyncIterator;
const TypedArrayProto = getPrototypeOf(Uint8Array.prototype);
const TypedArrayTag = uncurry(getOwnPropertyDescriptor(TypedArrayProto, SymbolToStringTag).get);
const ArrayBufferByteLength = uncurry(getOwnPropertyDescriptor(ArrayBuffer.prototype, "byteLength").get);
const ErrorCaptureStackTrace = Error.captureStackTrace;
const FunctionToString = uncurry(Function.prototype.toString);
const ObjectToString = uncurry(Object.prototype.toString);
const DateToISOString = uncurry(Date.prototype.toISOString);
const DateGetTime = uncurry(Date.prototype.getTime);
const RegExpToString = uncurry(RegExp.prototype.toString);
const StringReplace = uncurry(String.prototype.replace);
const JSONStringify = JSON.stringify;
const isTypedArray = (v) => TypedArrayTag(v) !== undefined;
const isArrayBuffer = (v) => { try { ArrayBufferByteLength(v); return true; } catch { return false; } };
const kInspect = Symbol.for("tsbox.inspect");
const kDenoInspect = Symbol.for("Deno.customInspect");
const kNodeInspect = Symbol.for("nodejs.util.inspect.custom");

const g = globalThis;
setPrototypeOf(N, null);
freeze(N);

function defineGlobal(name, value, enumerable = false) {
  defineProperty(g, name, { value, writable: true, enumerable, configurable: true });
}
function brand(cls, tag) {
  defineProperty(cls.prototype, SymbolToStringTag, { value: tag, configurable: true });
}
const illegal = () => { throw new TypeError("Illegal constructor"); };
const kPrivate = Symbol("tsbox.private");

// -------------------------------------------------------------------------------- inspect
const builtinErrorNames = new Set(["Error", "TypeError", "RangeError", "SyntaxError", "ReferenceError", "EvalError", "URIError", "AggregateError", "SuppressedError"]);

function quoteString(s) {
  return JSONStringify(s);
}

function fnDescription(v) {
  let src = "";
  try { src = FunctionToString(v); } catch { /* proxy */ }
  const name = v.name ? `: ${v.name}` : " (anonymous)";
  if (/^class\b/.test(src)) {
    const p = getPrototypeOf(v);
    const ext = p && p.name ? ` extends ${p.name}` : "";
    return `[class ${v.name || "(anonymous)"}${ext}]`;
  }
  const tag = v[SymbolToStringTag];
  if (tag === "AsyncFunction") return `[AsyncFunction${name}]`;
  if (tag === "GeneratorFunction") return `[GeneratorFunction${name}]`;
  if (tag === "AsyncGeneratorFunction") return `[AsyncGeneratorFunction${name}]`;
  return `[Function${name}]`;
}

function ctorName(v) {
  let p = v;
  try {
    while ((p = getPrototypeOf(p)) !== null) {
      const d = getOwnPropertyDescriptor(p, "constructor");
      if (d && typeof d.value === "function" && d.value.name) return d.value.name;
    }
  } catch { /* proxy */ }
  return null;
}

function keyString(k) {
  if (typeof k === "symbol") return `[${k.toString()}]`;
  return /^[A-Za-z_$][A-Za-z0-9_$]*$/.test(k) ? k : quoteString(k);
}

function inspect(value, opts) {
  const depth = opts && typeof opts.depth === "number" ? opts.depth : 4;
  const seen = [];
  return fmt(value, 0, depth, seen, true);
}

function fmtPrimitive(v, top) {
  switch (typeof v) {
    case "string": return top ? v : quoteString(v);
    case "number": return objectIs(v, -0) ? "-0" : String(v);
    case "bigint": return `${v}n`;
    case "symbol": return v.toString();
    case "undefined": return "undefined";
    case "boolean": return String(v);
  }
  return v === null ? "null" : undefined;
}

function wrap(prefix, items, open, close, level) {
  if (items.length === 0) return `${prefix}${open}${close}`;
  const one = `${prefix}${open} ${ArrayJoin(items, ", ")} ${close}`;
  if (one.length <= 72 && !items.some((x) => x.includes("\n"))) return one;
  const ind = "  ".repeat(level + 1);
  return `${prefix}${open}\n${ind}${ArrayJoin(items.map((x) => x.replace(/\n/g, "\n" + ind)), ",\n" + ind)},\n${"  ".repeat(level)}${close}`;
}

function ownEntries(v, level, depth, seen, skipIndices) {
  const out = [];
  let names;
  try { names = [...getOwnPropertyNames(v), ...getOwnPropertySymbols(v)]; } catch { return out; }
  for (const k of names) {
    if (skipIndices && typeof k === "string" && /^(0|[1-9]\d*)$/.test(k)) continue;
    let d;
    try { d = getOwnPropertyDescriptor(v, k); } catch { continue; }
    if (!d || (!d.enumerable && typeof k !== "symbol")) continue;
    if (!d.enumerable) continue;
    let s;
    if ("value" in d) s = fmt(d.value, level + 1, depth, seen, false);
    else s = d.get && d.set ? "[Getter/Setter]" : d.get ? "[Getter]" : "[Setter]";
    ArrayPush(out, `${keyString(k)}: ${s}`);
  }
  return out;
}

function fmtError(e) {
  let stack;
  try { stack = e.stack; } catch { /* ignore */ }
  if (typeof stack === "string" && stack) return stack;
  try { return `${e.name}: ${e.message}`; } catch { return "[Error]"; }
}

function fmt(v, level, depth, seen, top) {
  const p = fmtPrimitive(v, top);
  if (p !== undefined) return p;
  if (typeof v === "function" && !v[kInspect] && !v[kDenoInspect]) {
    const base = fnDescription(v);
    if (level > depth) return base;
    const extra = ownEntries(v, level, depth, seen, false).filter((x) => !/^(length|name|prototype):/.test(x));
    return extra.length ? wrap(base + " ", extra, "{", "}", level) : base;
  }
  if (seen.includes(v)) return "[Circular]";
  // custom inspection
  for (const sym of [kInspect, kDenoInspect, kNodeInspect]) {
    let f;
    try { f = v[sym]; } catch { f = undefined; }
    if (typeof f === "function") {
      try {
        ArrayPush(seen, v);
        const r = ReflectApply(f, v, sym === kNodeInspect ? [depth - level, { depth }, (x, o) => inspect(x, o)] : [(x, o) => inspect(x, o), { depth }]);
        seen.pop();
        return typeof r === "string" ? r : fmt(r, level, depth, seen, false);
      } catch { seen.pop(); }
    }
  }
  if (v instanceof Error || (ObjectToString(v) === "[object Error]")) {
    const s = fmtError(v);
    if (level > depth) return `[${ctorName(v) || "Error"}]`;
    ArrayPush(seen, v);
    const extra = ownEntries(v, level, depth, seen, false).filter((x) => !/^(stack|message):/.test(x));
    let c = "";
    try {
      if ("cause" in v && !extra.some((x) => x.startsWith("cause:"))) c = `{ [cause]: ${fmt(v.cause, level + 1, depth, seen, false)} }`;
    } catch { /* ignore */ }
    seen.pop();
    return extra.length ? `${s} ${wrap("", extra, "{", "}", level)}` : c ? `${s} ${c}` : s;
  }
  const tag = ObjectToString(v);
  if (tag === "[object Date]") {
    try { return DateToISOString(v); } catch { return "Invalid Date"; }
  }
  if (tag === "[object RegExp]") {
    try { return RegExpToString(v); } catch { return "/(regexp)/"; }
  }
  if (tag === "[object Symbol]" || tag === "[object Number]" || tag === "[object String]" || tag === "[object Boolean]" || tag === "[object BigInt]") {
    try { return `[${tag.slice(8, -1)}: ${fmt(v.valueOf(), level, depth, seen, false)}]`; } catch { /* fallthrough */ }
  }
  if (tag === "[object Promise]") return "Promise { <unknown> }";
  if (tag === "[object WeakMap]") return "WeakMap { <items unknown> }";
  if (tag === "[object WeakSet]") return "WeakSet { <items unknown> }";
  if (tag === "[object WeakRef]") return "WeakRef { <target> }";
  const name = ctorName(v);
  if (level > depth) {
    if (ArrayIsArray(v)) return "[Array]";
    return `[${name || "Object"}]`;
  }
  ArrayPush(seen, v);
  try {
    if (ArrayIsArray(v)) {
      const items = [];
      const n = v.length;
      let holes = 0;
      for (let i = 0; i < n && items.length < 100; i++) {
        if (!(i in v)) { holes++; continue; }
        if (holes) { ArrayPush(items, `<${holes} empty item${holes > 1 ? "s" : ""}>`); holes = 0; }
        ArrayPush(items, fmt(v[i], level + 1, depth, seen, false));
      }
      if (holes) ArrayPush(items, `<${holes} empty item${holes > 1 ? "s" : ""}>`);
      if (n > 100) ArrayPush(items, `... ${n - 100} more items`);
      const extra = ownEntries(v, level, depth, seen, true).filter((x) => !x.startsWith("length:"));
      const pre = name && name !== "Array" ? `${name}(${n}) ` : "";
      return wrap(pre, [...items, ...extra], "[", "]", level);
    }
    if (isTypedArray(v)) {
      const t = TypedArrayTag(v);
      const items = [];
      const n = v.length;
      for (let i = 0; i < MathMin(n, 100); i++) ArrayPush(items, fmt(v[i], level + 1, depth, seen, false));
      if (n > 100) ArrayPush(items, `... ${n - 100} more items`);
      return wrap(`${t}(${n}) `, items, "[", "]", level);
    }
    if (tag === "[object ArrayBuffer]" || tag === "[object SharedArrayBuffer]") {
      let n = 0;
      try { n = v.byteLength; } catch { /* ignore */ }
      return `${tag.slice(8, -1)} { byteLength: ${n} }`;
    }
    if (tag === "[object Map]") {
      const items = [];
      for (const [k, x] of Map.prototype.entries.call(v)) {
        if (items.length >= 100) { ArrayPush(items, "..."); break; }
        ArrayPush(items, `${fmt(k, level + 1, depth, seen, false)} => ${fmt(x, level + 1, depth, seen, false)}`);
      }
      return wrap(`${name || "Map"}(${Map.prototype.__lookupGetter__("size").call(v)}) `, items, "{", "}", level);
    }
    if (tag === "[object Set]") {
      const items = [];
      for (const x of Set.prototype.values.call(v)) {
        if (items.length >= 100) { ArrayPush(items, "..."); break; }
        ArrayPush(items, fmt(x, level + 1, depth, seen, false));
      }
      return wrap(`${name || "Set"}(${Set.prototype.__lookupGetter__("size").call(v)}) `, items, "{", "}", level);
    }
    const items = ownEntries(v, level, depth, seen, false);
    let pre = "";
    let proto;
    try { proto = getPrototypeOf(v); } catch { proto = undefined; }
    if (proto === null) pre = "[Object: null prototype] ";
    else if (name && name !== "Object") pre = `${name} `;
    else if (tag !== "[object Object]" && tag.startsWith("[object ")) pre = `${tag.slice(8, -1)} `;
    return wrap(pre, items, "{", "}", level);
  } finally {
    seen.pop();
  }
}

// --------------------------------------------------------------------------------- errors
let uncaughtFn = null;
let globalET; // EventTarget behind globalThis.addEventListener

function formatForStderr(e) {
  if (e instanceof Error) return fmtError(e);
  return inspect(e, { depth: 4 });
}

/** Rust calls this for exceptions from callbacks and unhandled rejections. */
function onError(kind, err) {
  let prevented = false;
  try {
    if (globalET) {
      const ev = kind === "error"
        ? new ErrorEvent("error", { error: err, message: err instanceof Error ? err.message : String(err), cancelable: true })
        : new PromiseRejectionEvent("unhandledrejection", { reason: err, promise: PromiseResolve(undefined), cancelable: true });
      etDispatch(globalET, ev, g);
      prevented = ev.defaultPrevented;
    }
  } catch { /* a broken listener must not hide the error */ }
  if (uncaughtFn) {
    uncaughtFn(kind, err);
    return;
  }
  if (prevented) return;
  N.writeErr(`error: Uncaught ${kind === "rejection" ? "(in promise) " : ""}${formatForStderr(err)}\n`);
  runUnload();
  N.exit(1);
}

function reportError(e) {
  onError("error", e);
}

// --------------------------------------------------------------------------------- timers
let nextTimerId = 1;
const timers = new Map();

function timerStart(cb, ms, args, repeat) {
  const id = nextTimerId++;
  MapSet(timers, id, { cb, args, repeat });
  ms = Number(ms);
  N.timerStart(id, ms > 0 ? ms : 0, repeat);
  return id;
}
function setTimeout(cb, ms = 0, ...args) { return timerStart(cb, ms, args, false); }
function setInterval(cb, ms = 0, ...args) { return timerStart(cb, ms, args, true); }
function clearTimeout(id = undefined) {
  id = Number(id);
  if (MapDelete(timers, id)) N.timerCancel(id);
}
const clearInterval = clearTimeout;
function onTimer(id) {
  const t = MapGet(timers, id);
  if (!t) return;
  if (!t.repeat) MapDelete(timers, id);
  if (typeof t.cb === "function") ReflectApply(t.cb, g, t.args);
  else (0, eval)(String(t.cb));
}
function refTimer(id) { if (MapHas(timers, Number(id))) N.timerRef(Number(id), true); }
function unrefTimer(id) { if (MapHas(timers, Number(id))) N.timerRef(Number(id), false); }

function queueMicrotask(cb) {
  if (typeof cb !== "function") throw new TypeError("The callback provided as parameter 1 is not a function.");
  PromiseThen(PromiseResolve(undefined), () => {
    try { cb(); } catch (e) { reportError(e); }
  });
}

// ------------------------------------------------------------------------- DOMException
const domCodes = {
  IndexSizeError: 1, HierarchyRequestError: 3, WrongDocumentError: 4, InvalidCharacterError: 5, NoModificationAllowedError: 7,
  NotFoundError: 8, NotSupportedError: 9, InvalidStateError: 11, SyntaxError: 12, InvalidModificationError: 13,
  NamespaceError: 14, InvalidAccessError: 15, TypeMismatchError: 17, SecurityError: 18, NetworkError: 19, AbortError: 20,
  URLMismatchError: 21, QuotaExceededError: 22, TimeoutError: 23, InvalidNodeTypeError: 24, DataCloneError: 25,
};
class DOMException extends Error {
  #name;
  #code;
  constructor(message = "", name = "Error") {
    super(String(message));
    if (typeof name === "object" && name !== null) name = name.name ?? "Error";
    this.#name = String(name);
    this.#code = domCodes[this.#name] ?? 0;
  }
  get name() { return this.#name; }
  get code() { return this.#code; }
}
defineProperty(DOMException.prototype, "message", {
  get() { return getOwnPropertyDescriptor(this, "message")?.value ?? ""; }, configurable: true,
});
for (const [k, v] of Object.entries(domCodes)) {
  const c = k.replace(/([a-z])([A-Z])/g, "$1_$2").toUpperCase().replace(/_ERROR$/, "_ERR");
  defineProperty(DOMException, c, { value: v, enumerable: true });
  defineProperty(DOMException.prototype, c, { value: v, enumerable: true });
}
const dom = (msg, name) => new DOMException(msg, name);

// --------------------------------------------------------------------------- Event / EventTarget
class Event {
  #type; #bubbles; #cancelable; #composed; #canceled = false; #stop = false; #stopImm = false;
  #target = null; #current = null; #phase = 0; #timeStamp;
  constructor(type, init = {}) {
    if (arguments.length === 0) throw new TypeError("Event constructor requires a type");
    this.#type = String(type);
    this.#bubbles = !!init?.bubbles;
    this.#cancelable = !!init?.cancelable;
    this.#composed = !!init?.composed;
    this.#timeStamp = N.now();
  }
  get type() { return this.#type; }
  get bubbles() { return this.#bubbles; }
  get cancelable() { return this.#cancelable; }
  get composed() { return this.#composed; }
  get defaultPrevented() { return this.#canceled; }
  get returnValue() { return !this.#canceled; }
  get target() { return this.#target; }
  get srcElement() { return this.#target; }
  get currentTarget() { return this.#current; }
  get eventPhase() { return this.#phase; }
  get timeStamp() { return this.#timeStamp; }
  get isTrusted() { return false; }
  get cancelBubble() { return this.#stop; }
  set cancelBubble(v) { if (v) this.#stop = true; }
  composedPath() { return this.#current ? [this.#current] : []; }
  preventDefault() { if (this.#cancelable) this.#canceled = true; }
  stopPropagation() { this.#stop = true; }
  stopImmediatePropagation() { this.#stop = true; this.#stopImm = true; }
  static _set(ev, target, phase) { ev.#target = target; ev.#current = target; ev.#phase = phase; }
  static _clear(ev) { ev.#current = null; ev.#phase = 0; }
  static _stopped(ev) { return ev.#stopImm; }
  [kInspect](insp) { return `${this.constructor.name} ${insp({ type: this.type, defaultPrevented: this.defaultPrevented, cancelable: this.cancelable, timeStamp: this.timeStamp })}`; }
}
for (const [k, v] of [["NONE", 0], ["CAPTURING_PHASE", 1], ["AT_TARGET", 2], ["BUBBLING_PHASE", 3]]) {
  defineProperty(Event, k, { value: v, enumerable: true });
  defineProperty(Event.prototype, k, { value: v, enumerable: true });
}
const setEventTarget = Event._set, clearEvent = Event._clear, immStopped = Event._stopped;
delete Event._set; delete Event._clear; delete Event._stopped;

class CustomEvent extends Event {
  #detail;
  constructor(type, init = {}) { super(type, init); this.#detail = init?.detail ?? null; }
  get detail() { return this.#detail; }
}
class ErrorEvent extends Event {
  #i;
  constructor(type, init = {}) { super(type, init); this.#i = { message: "", filename: "", lineno: 0, colno: 0, error: undefined, ...init }; }
  get message() { return String(this.#i.message); }
  get filename() { return String(this.#i.filename); }
  get lineno() { return this.#i.lineno >>> 0; }
  get colno() { return this.#i.colno >>> 0; }
  get error() { return this.#i.error; }
}
class PromiseRejectionEvent extends Event {
  #p; #r;
  constructor(type, init = {}) { super(type, init); this.#p = init?.promise; this.#r = init?.reason; }
  get promise() { return this.#p; }
  get reason() { return this.#r; }
}
class MessageEvent extends Event {
  #i;
  constructor(type, init = {}) { super(type, init); this.#i = { data: null, origin: "", lastEventId: "", source: null, ports: [], ...init }; }
  get data() { return this.#i.data; }
  get origin() { return this.#i.origin; }
  get lastEventId() { return this.#i.lastEventId; }
  get source() { return this.#i.source; }
  get ports() { return this.#i.ports; }
}
class CloseEvent extends Event {
  #i;
  constructor(type, init = {}) { super(type, init); this.#i = { wasClean: false, code: 0, reason: "", ...init }; }
  get wasClean() { return !!this.#i.wasClean; }
  get code() { return this.#i.code; }
  get reason() { return String(this.#i.reason); }
}
class ProgressEvent extends Event {
  #i;
  constructor(type, init = {}) { super(type, init); this.#i = { lengthComputable: false, loaded: 0, total: 0, ...init }; }
  get lengthComputable() { return !!this.#i.lengthComputable; }
  get loaded() { return this.#i.loaded; }
  get total() { return this.#i.total; }
}

const etListeners = new WeakMap();
function listenersOf(t) {
  let m = etListeners.get(t);
  if (!m) { m = new Map(); etListeners.set(t, m); }
  return m;
}
function normOpts(o) {
  if (typeof o === "boolean") return { capture: o, once: false, passive: false, signal: undefined };
  return { capture: !!o?.capture, once: !!o?.once, passive: !!o?.passive, signal: o?.signal };
}
function etAdd(t, type, cb, options) {
  if (cb === null || cb === undefined) return;
  const o = normOpts(options);
  if (o.signal && o.signal.aborted) return;
  const m = listenersOf(t);
  type = String(type);
  let list = m.get(type);
  if (!list) { list = []; m.set(type, list); }
  if (list.some((l) => l.cb === cb && l.capture === o.capture)) return;
  const entry = { cb, capture: o.capture, once: o.once, passive: o.passive, removed: false };
  list.push(entry);
  if (o.signal) o.signal.addEventListener("abort", () => etRemove(t, type, cb, o));
}
function etRemove(t, type, cb, options) {
  const o = normOpts(options);
  const list = listenersOf(t).get(String(type));
  if (!list) return;
  const i = list.findIndex((l) => l.cb === cb && l.capture === o.capture);
  if (i >= 0) { list[i].removed = true; list.splice(i, 1); }
}
function etDispatch(t, ev, thisArg) {
  setEventTarget(ev, thisArg, 2);
  const list = listenersOf(t).get(ev.type);
  if (list) {
    for (const l of [...list]) {
      if (l.removed) continue;
      if (l.once) etRemove(t, ev.type, l.cb, l.capture);
      try {
        if (typeof l.cb === "function") ReflectApply(l.cb, thisArg, [ev]);
        else if (l.cb && typeof l.cb.handleEvent === "function") l.cb.handleEvent(ev);
      } catch (e) {
        if (t === globalET && (ev.type === "error" || ev.type === "unhandledrejection")) throw e;
        reportError(e);
      }
      if (immStopped(ev)) break;
    }
  }
  // on<type> attribute handler
  const h = handlerAttrs.get(t)?.get(ev.type);
  if (typeof h === "function" && !immStopped(ev)) {
    try { ReflectApply(h, thisArg, [ev]); } catch (e) { reportError(e); }
  }
  clearEvent(ev);
  return !ev.defaultPrevented;
}
const handlerAttrs = new WeakMap();
function defineHandler(proto, type) {
  defineProperty(proto, "on" + type, {
    get() { return handlerAttrs.get(this)?.get(type) ?? null; },
    set(v) {
      let m = handlerAttrs.get(this);
      if (!m) { m = new Map(); handlerAttrs.set(this, m); }
      m.set(type, typeof v === "function" ? v : null);
      if (this instanceof MessagePort && type === "message") this.start();
    },
    configurable: true, enumerable: true,
  });
}

class EventTarget {
  constructor() { listenersOf(this); }
  addEventListener(type, cb, options) { etAdd(this ?? g, type, cb, options); }
  removeEventListener(type, cb, options) { etRemove(this ?? g, type, cb, options); }
  dispatchEvent(ev) {
    if (!(ev instanceof Event)) throw new TypeError("Argument 1 is not an Event");
    return etDispatch(this ?? g, ev, this ?? g);
  }
}

// ------------------------------------------------------------------------ AbortController
const kAbort = Symbol("abort");
class AbortSignal extends EventTarget {
  #aborted = false;
  #reason = undefined;
  constructor(key) { if (key !== kPrivate) illegal(); super(); }
  get aborted() { return this.#aborted; }
  get reason() { return this.#reason; }
  throwIfAborted() { if (this.#aborted) throw this.#reason; }
  [kAbort](reason) {
    if (this.#aborted) return;
    this.#aborted = true;
    this.#reason = reason === undefined ? dom("The signal has been aborted", "AbortError") : reason;
    this.dispatchEvent(new Event("abort"));
  }
  static abort(reason) { const s = new AbortSignal(kPrivate); s[kAbort](reason); return s; }
  static timeout(ms) {
    const s = new AbortSignal(kPrivate);
    const id = setTimeout(() => s[kAbort](dom("Signal timed out.", "TimeoutError")), Number(ms));
    unrefTimer(id);
    return s;
  }
  static any(signals) {
    const s = new AbortSignal(kPrivate);
    for (const x of signals) if (x.aborted) { s[kAbort](x.reason); return s; }
    for (const x of signals) x.addEventListener("abort", () => s[kAbort](x.reason), { once: true });
    return s;
  }
}
defineHandler(AbortSignal.prototype, "abort");
class AbortController {
  #signal = new AbortSignal(kPrivate);
  get signal() { return this.#signal; }
  abort(reason) { this.#signal[kAbort](reason); }
}

// -------------------------------------------------------------------------- base64, text
const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
const b64rev = new Uint8Array(256).fill(255);
for (let i = 0; i < 64; i++) b64rev[b64.charCodeAt(i)] = i;
function btoa(data) {
  if (arguments.length === 0) throw new TypeError("1 argument required");
  const s = String(data);
  let out = "";
  const parts = [];
  for (let i = 0; i < s.length; i += 3) {
    const a = s.charCodeAt(i), b = s.charCodeAt(i + 1), c = s.charCodeAt(i + 2);
    if (a > 255 || b > 255 || c > 255) throw dom("Invalid character", "InvalidCharacterError");
    const n = (a << 16) | ((b || 0) << 8) | (c || 0);
    out += b64[n >> 18] + b64[(n >> 12) & 63] + (i + 1 < s.length ? b64[(n >> 6) & 63] : "=") + (i + 2 < s.length ? b64[n & 63] : "=");
    if (out.length > 8192) { parts.push(out); out = ""; }
  }
  parts.push(out);
  return parts.join("");
}
function atob(data) {
  if (arguments.length === 0) throw new TypeError("1 argument required");
  let s = StringReplace(String(data), /[\t\n\f\r ]/g, "");
  if (s.length % 4 === 0) s = StringReplace(s, /==?$/, "");
  if (s.length % 4 === 1 || /[^A-Za-z0-9+/]/.test(s)) throw dom("Failed to decode base64", "InvalidCharacterError");
  let out = "";
  const parts = [];
  let buf = 0, bits = 0;
  for (let i = 0; i < s.length; i++) {
    buf = (buf << 6) | b64rev[s.charCodeAt(i)];
    bits += 6;
    if (bits >= 8) { bits -= 8; out += StringFromCharCode((buf >> bits) & 255); }
    if (out.length > 8192) { parts.push(out); out = ""; }
  }
  parts.push(out);
  return parts.join("");
}

function toBytes(src, what = "BufferSource") {
  if (isTypedArray(src) || src instanceof DataView) return new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
  if (isArrayBuffer(src) || ObjectToString(src) === "[object SharedArrayBuffer]") return new Uint8Array(src);
  throw new TypeError(`Argument is not a ${what}`);
}
function copyBytes(src) { return new Uint8Array(toBytes(src)); }

class TextEncoder {
  get encoding() { return "utf-8"; }
  encode(input = "") { return N.utf8Encode(String(input)); }
  encodeInto(src, dest) {
    if (!(dest instanceof Uint8Array)) throw new TypeError("Argument 2 is not a Uint8Array");
    const [read, written] = N.utf8EncodeInto(String(src), dest);
    return { read, written };
  }
}
const decLabels = new Map();
for (const l of ["utf-8", "utf8", "unicode-1-1-utf-8", "unicode11utf8", "unicode20utf8", "x-unicode20utf8"]) decLabels.set(l, "utf-8");
for (const l of ["utf-16le", "utf-16", "ucs-2", "unicode", "csunicode", "iso-10646-ucs-2", "unicodefeff"]) decLabels.set(l, "utf-16le");
decLabels.set("utf-16be", "utf-16be");
decLabels.set("unicodefffe", "utf-16be");
for (const l of ["latin1", "iso-8859-1", "iso8859-1", "iso88591", "iso_8859-1", "l1", "ascii", "us-ascii", "windows-1252", "cp1252", "x-cp1252", "cp819", "ibm819", "iso-ir-100", "csisolatin1", "ansi_x3.4-1968"]) decLabels.set(l, "windows-1252");
const cp1252 = [8364, 129, 8218, 402, 8222, 8230, 8224, 8225, 710, 8240, 352, 8249, 338, 141, 381, 143, 144, 8216, 8217, 8220, 8221, 8226, 8211, 8212, 732, 8482, 353, 8250, 339, 157, 382, 376];

function utf8Incomplete(b) {
  // number of trailing bytes that start an incomplete sequence
  const n = b.length;
  for (let k = 1; k <= MathMin(3, n); k++) {
    const c = b[n - k];
    if ((c & 0xc0) === 0x80) continue;
    const need = c >= 0xf0 ? 4 : c >= 0xe0 ? 3 : c >= 0xc0 ? 2 : 1;
    return need > k ? k : 0;
  }
  return 0;
}

class TextDecoder {
  #enc; #fatal; #ignoreBOM; #pending = null; #bomSeen = false;
  constructor(label = "utf-8", options = {}) {
    const enc = decLabels.get(String(label).trim().toLowerCase());
    if (!enc) throw new RangeError(`The encoding label provided ('${label}') is invalid.`);
    this.#enc = enc;
    this.#fatal = !!options?.fatal;
    this.#ignoreBOM = !!options?.ignoreBOM;
  }
  get encoding() { return this.#enc; }
  get fatal() { return this.#fatal; }
  get ignoreBOM() { return this.#ignoreBOM; }
  decode(input = undefined, options = {}) {
    const stream = !!options?.stream;
    let b = input === undefined ? new Uint8Array(0) : toBytes(input);
    if (this.#pending) {
      const nb = new Uint8Array(this.#pending.length + b.length);
      nb.set(this.#pending); nb.set(b, this.#pending.length);
      b = nb;
      this.#pending = null;
    }
    let keep = 0;
    if (this.#enc === "utf-8") {
      if (stream) keep = utf8Incomplete(b);
    } else if (this.#enc !== "windows-1252") {
      if (stream) keep = b.length & 1;
    }
    if (keep) { this.#pending = b.slice(b.length - keep); b = b.subarray(0, b.length - keep); }
    let s;
    if (this.#enc === "utf-8") {
      if (!this.#bomSeen && !this.#ignoreBOM && b.length >= 3 && b[0] === 0xef && b[1] === 0xbb && b[2] === 0xbf) b = b.subarray(3);
      s = N.utf8Decode(b, this.#fatal);
    } else if (this.#enc === "windows-1252") {
      const parts = [];
      for (let i = 0; i < b.length; i += 4096) {
        const chunk = [];
        for (let j = i; j < MathMin(b.length, i + 4096); j++) { const c = b[j]; ArrayPush(chunk, c >= 0x80 && c < 0xa0 ? cp1252[c - 0x80] : c); }
        ArrayPush(parts, StringFromCharCode(...chunk));
      }
      s = parts.join("");
    } else {
      const be = this.#enc === "utf-16be";
      const parts = [];
      let start = 0;
      if (!this.#bomSeen && !this.#ignoreBOM && b.length >= 2 && ((be && b[0] === 0xfe && b[1] === 0xff) || (!be && b[0] === 0xff && b[1] === 0xfe))) start = 2;
      for (let i = start; i + 1 < b.length; i += 2) ArrayPush(parts, be ? (b[i] << 8) | b[i + 1] : b[i] | (b[i + 1] << 8));
      if (!stream && b.length & 1) { if (this.#fatal) throw new TypeError("The encoded data is not valid."); ArrayPush(parts, 0xfffd); }
      s = "";
      for (let i = 0; i < parts.length; i += 4096) s += StringFromCharCode(...parts.slice(i, i + 4096));
      if (this.#fatal && !s.isWellFormed()) throw new TypeError("The encoded data is not valid.");
      s = s.toWellFormed();
    }
    if (b.length) this.#bomSeen = true;
    if (!stream) {
      if (this.#pending) {
        const p = this.#pending; this.#pending = null;
        if (this.#fatal) throw new TypeError("The encoded data is not valid.");
        s += "�".repeat(this.#enc === "utf-8" ? 1 : p.length ? 1 : 0);
      }
      this.#bomSeen = false;
    }
    return s;
  }
}

// ------------------------------------------------------------------------------------ URL
function formEncode(s) {
  const b = N.utf8Encode(String(s));
  let out = "";
  for (let i = 0; i < b.length; i++) {
    const c = b[i];
    if ((c >= 0x30 && c <= 0x39) || (c >= 0x41 && c <= 0x5a) || (c >= 0x61 && c <= 0x7a) || c === 0x2a || c === 0x2d || c === 0x2e || c === 0x5f) out += StringFromCharCode(c);
    else if (c === 0x20) out += "+";
    else out += "%" + (c < 16 ? "0" : "") + c.toString(16).toUpperCase();
  }
  return out;
}
function percentDecode(s) {
  const b = N.utf8Encode(s);
  const out = new Uint8Array(b.length);
  let n = 0;
  const hex = (c) => (c >= 48 && c <= 57 ? c - 48 : c >= 65 && c <= 70 ? c - 55 : c >= 97 && c <= 102 ? c - 87 : -1);
  for (let i = 0; i < b.length; i++) {
    if (b[i] === 0x25 && i + 2 < b.length && hex(b[i + 1]) >= 0 && hex(b[i + 2]) >= 0) {
      out[n++] = (hex(b[i + 1]) << 4) | hex(b[i + 2]);
      i += 2;
    } else out[n++] = b[i];
  }
  return N.utf8Decode(out.subarray(0, n), false);
}
function formParse(s) {
  const list = [];
  for (const part of String(s).split("&")) {
    if (!part) continue;
    const i = part.indexOf("=");
    const k = i >= 0 ? part.slice(0, i) : part;
    const v = i >= 0 ? part.slice(i + 1) : "";
    list.push([percentDecode(k.replace(/\+/g, " ")), percentDecode(v.replace(/\+/g, " "))]);
  }
  return list;
}
const usvString = (s) => String(s).toWellFormed();

const kUrlUpdate = Symbol("urlUpdate");
class URLSearchParams {
  #list = [];
  #url = null;
  constructor(init = "") {
    if (init && typeof init === "object") {
      if (typeof init[SymbolIterator] === "function") {
        for (const pair of init) {
          const p = [...pair];
          if (p.length !== 2) throw new TypeError("Each query pair must be an iterable [name, value] tuple");
          this.#list.push([usvString(p[0]), usvString(p[1])]);
        }
      } else {
        for (const k of objectKeys(init)) this.#list.push([usvString(k), usvString(init[k])]);
      }
    } else {
      let s = usvString(init);
      if (s.startsWith("?")) s = s.slice(1);
      this.#list = formParse(s);
    }
  }
  static _attach(p, url) { p.#url = url; }
  static _reset(p, query) { p.#list = formParse(query); }
  #update() { if (this.#url) this.#url[kUrlUpdate](this.toString()); }
  get size() { return this.#list.length; }
  append(n, v) { this.#list.push([usvString(n), usvString(v)]); this.#update(); }
  delete(n, v = undefined) {
    n = usvString(n);
    this.#list = this.#list.filter(([k, x]) => !(k === n && (v === undefined || x === usvString(v))));
    this.#update();
  }
  get(n) { n = usvString(n); const e = this.#list.find(([k]) => k === n); return e ? e[1] : null; }
  getAll(n) { n = usvString(n); return this.#list.filter(([k]) => k === n).map(([, v]) => v); }
  has(n, v = undefined) { n = usvString(n); return this.#list.some(([k, x]) => k === n && (v === undefined || x === usvString(v))); }
  set(n, v) {
    n = usvString(n); v = usvString(v);
    const i = this.#list.findIndex(([k]) => k === n);
    if (i < 0) this.#list.push([n, v]);
    else { this.#list[i][1] = v; this.#list = this.#list.filter(([k], j) => j <= i || k !== n); }
    this.#update();
  }
  sort() {
    const cmp = (a, b) => { for (let i = 0; i < MathMin(a.length, b.length); i++) { const d = a.charCodeAt(i) - b.charCodeAt(i); if (d) return d; } return a.length - b.length; };
    this.#list = this.#list.map((e, i) => [e, i]).sort((x, y) => cmp(x[0][0], y[0][0]) || x[1] - y[1]).map((x) => x[0]);
    this.#update();
  }
  forEach(cb, thisArg = undefined) { for (const [k, v] of [...this.#list]) ReflectApply(cb, thisArg, [v, k, this]); }
  *entries() { for (let i = 0; i < this.#list.length; i++) yield [this.#list[i][0], this.#list[i][1]]; }
  *keys() { for (const [k] of this.entries()) yield k; }
  *values() { for (const [, v] of this.entries()) yield v; }
  [SymbolIterator]() { return this.entries(); }
  toString() { return this.#list.map(([k, v]) => formEncode(k) + "=" + formEncode(v)).join("&"); }
  [kInspect](insp) { return `URLSearchParams ${insp(Object.fromEntries(this.#list))}`; }
}
const attachParams = URLSearchParams._attach, resetParams = URLSearchParams._reset;
delete URLSearchParams._attach; delete URLSearchParams._reset;
brand(URLSearchParams, "URLSearchParams");

const U_HREF = 0, U_PROTOCOL = 1, U_USERNAME = 2, U_PASSWORD = 3, U_HOST = 4, U_HOSTNAME = 5, U_PORT = 6, U_PATH = 7, U_SEARCH = 8, U_HASH = 9, U_ORIGIN = 10;
const blobURLs = { __proto__: null };
class URL {
  #p;
  #params = null;
  constructor(url, base = undefined) {
    if (arguments.length === 0) throw new TypeError("1 argument required");
    const p = N.urlParse(usvString(url), base === undefined ? undefined : usvString(base));
    if (!p) throw new TypeError(`Invalid URL: '${String(url).slice(0, 200)}'` + (base !== undefined ? ` with base '${String(base).slice(0, 200)}'` : ""));
    this.#p = p;
  }
  static canParse(url, base = undefined) { return N.urlParse(usvString(url), base === undefined ? undefined : usvString(base)) !== null; }
  static parse(url, base = undefined) { try { return new URL(url, base); } catch { return null; } }
  // blob: URLs only as names (registry in this process); nothing here can load them (no fetch, no import, no Worker)
  static createObjectURL(obj) {
    if (!(obj instanceof Blob)) throw new TypeError("URL.createObjectURL: argument is not a Blob");
    const u = "blob:null/" + crypto.randomUUID();
    blobURLs[u] = obj;
    return u;
  }
  static revokeObjectURL(url) { delete blobURLs[String(url)]; }
  #set(what, v) {
    const p = N.urlSet(this.#p[U_HREF], what, usvString(v));
    if (p) this.#p = p;
    if (what === "search" && this.#params) resetParams(this.#params, this.#p[U_SEARCH].slice(1));
  }
  [kUrlUpdate](query) { const p = N.urlSet(this.#p[U_HREF], "search", query); if (p) this.#p = p; }
  get href() { return this.#p[U_HREF]; }
  set href(v) {
    const p = N.urlParse(usvString(v), undefined);
    if (!p) throw new TypeError(`Invalid URL: '${v}'`);
    this.#p = p;
    if (this.#params) resetParams(this.#params, p[U_SEARCH].slice(1));
  }
  get origin() { return this.#p[U_ORIGIN]; }
  get protocol() { return this.#p[U_PROTOCOL]; }
  set protocol(v) { this.#set("protocol", v); }
  get username() { return this.#p[U_USERNAME]; }
  set username(v) { this.#set("username", v); }
  get password() { return this.#p[U_PASSWORD]; }
  set password(v) { this.#set("password", v); }
  get host() { return this.#p[U_HOST]; }
  set host(v) { this.#set("host", v); }
  get hostname() { return this.#p[U_HOSTNAME]; }
  set hostname(v) { this.#set("hostname", v); }
  get port() { return this.#p[U_PORT]; }
  set port(v) { this.#set("port", v); }
  get pathname() { return this.#p[U_PATH]; }
  set pathname(v) { this.#set("pathname", v); }
  get search() { return this.#p[U_SEARCH]; }
  set search(v) { this.#set("search", v); }
  get hash() { return this.#p[U_HASH]; }
  set hash(v) { this.#set("hash", v); }
  get searchParams() {
    if (!this.#params) { this.#params = new URLSearchParams(this.#p[U_SEARCH]); attachParams(this.#params, this); }
    return this.#params;
  }
  toString() { return this.#p[U_HREF]; }
  toJSON() { return this.#p[U_HREF]; }
  [kInspect](insp) {
    const o = {};
    for (const k of ["href", "origin", "protocol", "username", "password", "host", "hostname", "port", "pathname", "hash", "search"]) o[k] = this[k];
    return `URL ${insp(o)}`;
  }
}
brand(URL, "URL");

// ---------------------------------------------------------------------- structuredClone
const errorCtors = { Error, EvalError, RangeError, ReferenceError, SyntaxError, TypeError, URIError };
function structuredClone(value, options = undefined) {
  if (arguments.length === 0) throw new TypeError("1 argument required");
  const transfer = options?.transfer ? [...options.transfer] : [];
  const memo = new Map();
  for (const t of transfer) {
    if (!isArrayBuffer(t)) {
      if (t instanceof MessagePort) continue;
      throw dom("Value not transferable", "DataCloneError");
    }
    if (memo.has(t)) throw dom("Duplicate transferable", "DataCloneError");
    memo.set(t, null);
  }
  const transferred = new Map();
  for (const t of transfer) if (isArrayBuffer(t)) { memo.delete(t); transferred.set(t, true); }
  const out = clone(value, memo, transferred);
  return out;
}
function cloneFail(what) { throw dom(`${what} could not be cloned.`, "DataCloneError"); }
function clone(v, memo, transferred) {
  if (v === null || (typeof v !== "object" && typeof v !== "function")) {
    if (typeof v === "symbol") cloneFail("Symbol()");
    return v;
  }
  if (typeof v === "function") cloneFail(fnDescription(v));
  if (memo.has(v)) return memo.get(v);
  const tag = ObjectToString(v);
  let r;
  switch (tag) {
    case "[object Boolean]": r = new Boolean(v.valueOf()); break;
    case "[object Number]": r = new Number(v.valueOf()); break;
    case "[object String]": r = new String(v.valueOf()); break;
    case "[object BigInt]": r = O(v.valueOf()); break;
    case "[object Date]": r = new Date(DateGetTime(v)); break;
    case "[object RegExp]": r = new RegExp(v.source, v.flags); break;
    case "[object Symbol]": cloneFail("Symbol"); break;
    case "[object Promise]": case "[object WeakMap]": case "[object WeakSet]": case "[object WeakRef]": case "[object Generator]":
      cloneFail(tag.slice(8, -1));
  }
  if (r) { memo.set(v, r); return r; }
  if (isArrayBuffer(v)) {
    if (transferred.has(v)) r = v.transfer();
    else if (v.resizable) { r = new ArrayBuffer(v.byteLength, { maxByteLength: v.maxByteLength }); new Uint8Array(r).set(new Uint8Array(v)); }
    else r = v.slice(0);
    memo.set(v, r);
    return r;
  }
  if (isTypedArray(v) || v instanceof DataView) {
    const buf = clone(v.buffer, memo, transferred);
    const C = v instanceof DataView ? DataView : g[TypedArrayTag(v)];
    r = isTypedArray(v) ? new C(buf, v.byteOffset, v.length) : new C(buf, v.byteOffset, v.byteLength);
    memo.set(v, r);
    return r;
  }
  if (tag === "[object Map]") {
    r = new Map(); memo.set(v, r);
    for (const [k, x] of [...Map.prototype.entries.call(v)]) r.set(clone(k, memo, transferred), clone(x, memo, transferred));
    return r;
  }
  if (tag === "[object Set]") {
    r = new Set(); memo.set(v, r);
    for (const x of [...Set.prototype.values.call(v)]) r.add(clone(x, memo, transferred));
    return r;
  }
  if (v instanceof Blob) { r = blobClone(v); memo.set(v, r); return r; }
  if (v instanceof DOMException) { r = new DOMException(v.message, v.name); memo.set(v, r); return r; }
  if (v instanceof CryptoKey) { r = v; memo.set(v, r); return r; }
  if (tag === "[object Error]") {
    const name = v.name;
    const C = errorCtors[name] ?? Error;
    r = new C(v.message);
    memo.set(v, r);
    try { defineProperty(r, "stack", { value: v.stack, writable: true, configurable: true }); } catch { /* ignore */ }
    if ("cause" in v) r.cause = clone(v.cause, memo, transferred);
    return r;
  }
  if (ArrayIsArray(v)) {
    r = new Array(v.length); memo.set(v, r);
  } else {
    if (v instanceof EventTarget || v instanceof Event || v instanceof ReadableStream || v instanceof WritableStream) cloneFail(ctorName(v) || "object");
    r = {}; memo.set(v, r);
  }
  for (const k of objectKeys(v)) r[k] = clone(v[k], memo, transferred);
  return r;
}

// ------------------------------------------------------------------------------- crypto
const kKey = Symbol("key");
const hashNames = { "SHA-1": "SHA-1", "SHA-256": "SHA-256", "SHA-384": "SHA-384", "SHA-512": "SHA-512" };
const hashBlock = { "SHA-1": 64, "SHA-256": 64, "SHA-384": 128, "SHA-512": 128 };
function normHash(h) {
  const n = typeof h === "string" ? h : h?.name;
  const r = hashNames[String(n).toUpperCase()];
  if (!r) throw dom(`Unrecognized hash: ${n}`, "NotSupportedError");
  return r;
}
function normAlg(a) {
  const n = typeof a === "string" ? a : a?.name;
  if (typeof n !== "string") throw new TypeError("Algorithm: name is required");
  return String(n).toUpperCase();
}
class CryptoKey {
  #type; #extractable; #algorithm; #usages; #data;
  constructor(key, type, extractable, algorithm, usages, data) {
    if (key !== kPrivate) illegal();
    this.#type = type; this.#extractable = extractable; this.#algorithm = freeze(algorithm); this.#usages = freeze(usages); this.#data = data;
  }
  get type() { return this.#type; }
  get extractable() { return this.#extractable; }
  get algorithm() { return this.#algorithm; }
  get usages() { return this.#usages; }
  static _data(k) { return k.#data; }
  [kInspect](insp) { return `CryptoKey ${insp({ type: this.type, extractable: this.extractable, algorithm: this.algorithm, usages: this.usages })}`; }
}
const keyData = CryptoKey._data; delete CryptoKey._data;
brand(CryptoKey, "CryptoKey");

function b64url(bytes) { let s = ""; for (const c of bytes) s += StringFromCharCode(c); return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, ""); }
function unb64url(s) { s = String(s).replace(/-/g, "+").replace(/_/g, "/"); const b = atob(s); const u = new Uint8Array(b.length); for (let i = 0; i < b.length; i++) u[i] = b.charCodeAt(i); return u; }

const notSupported = (op) => Promise.reject(dom(`${op}: algorithm not supported by tsbox-js (supported: SHA digests, HMAC)`, "NotSupportedError"));
class SubtleCrypto {
  constructor(key) { if (key !== kPrivate) illegal(); }
  async digest(alg, data) {
    const n = normAlg(alg);
    if (!hashNames[n]) throw dom(`Unrecognized algorithm name`, "NotSupportedError");
    return N.digest(n, copyBytes(data));
  }
  async importKey(format, data, alg, extractable, usages) {
    const n = normAlg(alg);
    if (n !== "HMAC") return notSupported("importKey");
    const hash = normHash(alg.hash);
    let raw;
    if (format === "raw") raw = copyBytes(data);
    else if (format === "jwk") {
      if (data?.kty !== "oct" || typeof data.k !== "string") throw dom("Invalid JWK", "DataError");
      raw = unb64url(data.k);
    } else throw dom(`Unsupported format ${format}`, "NotSupportedError");
    if (raw.length === 0) throw dom("Key length is zero", "DataError");
    for (const u of usages) if (u !== "sign" && u !== "verify") throw new SyntaxError(`Invalid key usage '${u}'`);
    return new CryptoKey(kPrivate, "secret", !!extractable, { name: "HMAC", hash: { name: hash }, length: raw.length * 8 }, [...usages], raw);
  }
  async generateKey(alg, extractable, usages) {
    const n = normAlg(alg);
    if (n !== "HMAC") return notSupported("generateKey");
    const hash = normHash(alg.hash);
    const bits = alg.length ? Number(alg.length) : hashBlock[hash] * 8;
    const raw = new Uint8Array(MathMax(1, (bits + 7) >> 3));
    N.randomFill(raw);
    return new CryptoKey(kPrivate, "secret", !!extractable, { name: "HMAC", hash: { name: hash }, length: bits }, [...usages], raw);
  }
  async exportKey(format, key) {
    if (!(key instanceof CryptoKey)) throw new TypeError("Argument 2 is not a CryptoKey");
    if (!key.extractable) throw dom("key is not extractable", "InvalidAccessError");
    const raw = keyData(key);
    if (format === "raw") return raw.slice().buffer;
    if (format === "jwk") return { kty: "oct", k: b64url(raw), alg: "HS" + key.algorithm.hash.name.slice(4), key_ops: [...key.usages], ext: true };
    throw dom(`Unsupported format ${format}`, "NotSupportedError");
  }
  async sign(alg, key, data) {
    if (normAlg(alg) !== "HMAC") return notSupported("sign");
    if (!(key instanceof CryptoKey) || !key.usages.includes("sign")) throw dom("key does not allow sign", "InvalidAccessError");
    return N.hmac(key.algorithm.hash.name, keyData(key), copyBytes(data));
  }
  async verify(alg, key, sig, data) {
    if (normAlg(alg) !== "HMAC") return notSupported("verify");
    if (!(key instanceof CryptoKey) || !key.usages.includes("verify")) throw dom("key does not allow verify", "InvalidAccessError");
    const a = new Uint8Array(N.hmac(key.algorithm.hash.name, keyData(key), copyBytes(data)));
    const b = toBytes(sig);
    if (a.length !== b.length) return false;
    let d = 0;
    for (let i = 0; i < a.length; i++) d |= a[i] ^ b[i];
    return d === 0;
  }
  encrypt() { return notSupported("encrypt"); }
  decrypt() { return notSupported("decrypt"); }
  deriveBits() { return notSupported("deriveBits"); }
  deriveKey() { return notSupported("deriveKey"); }
  wrapKey() { return notSupported("wrapKey"); }
  unwrapKey() { return notSupported("unwrapKey"); }
}
brand(SubtleCrypto, "SubtleCrypto");
const subtle = new SubtleCrypto(kPrivate);
const intTypes = new Set(["Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array", "Int32Array", "Uint32Array", "BigInt64Array", "BigUint64Array"]);
class Crypto {
  constructor(key) { if (key !== kPrivate) illegal(); }
  get subtle() { return subtle; }
  getRandomValues(a) {
    if (!isTypedArray(a) || !intTypes.has(TypedArrayTag(a))) throw dom("The provided ArrayBufferView is not an integer array type", "TypeMismatchError");
    if (a.byteLength > 65536) throw dom(`The ArrayBufferView's byte length (${a.byteLength}) exceeds the number of bytes of entropy available via this API (65536)`, "QuotaExceededError");
    N.randomFill(a);
    return a;
  }
  randomUUID() {
    const b = new Uint8Array(16);
    N.randomFill(b);
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    let h = "";
    for (let i = 0; i < 16; i++) { h += (b[i] < 16 ? "0" : "") + b[i].toString(16); if (i === 3 || i === 5 || i === 7 || i === 9) h += "-"; }
    return h;
  }
}
brand(Crypto, "Crypto");
const crypto = new Crypto(kPrivate);

// ---------------------------------------------------------------------------- performance
let timeOrigin = 0;
const perfEntries = [];
class PerformanceEntry {
  #name; #type; #start; #dur; #detail;
  constructor(key, name, type, start, dur, detail) { if (key !== kPrivate) illegal(); this.#name = name; this.#type = type; this.#start = start; this.#dur = dur; this.#detail = detail; }
  get name() { return this.#name; }
  get entryType() { return this.#type; }
  get startTime() { return this.#start; }
  get duration() { return this.#dur; }
  get detail() { return this.#detail; }
  toJSON() { return { name: this.name, entryType: this.entryType, startTime: this.startTime, duration: this.duration, detail: this.detail }; }
}
class PerformanceMark extends PerformanceEntry {}
class PerformanceMeasure extends PerformanceEntry {}
class Performance extends EventTarget {
  constructor(key) { if (key !== kPrivate) illegal(); super(); }
  now() { return N.now(); }
  get timeOrigin() { return timeOrigin; }
  toJSON() { return { timeOrigin }; }
  mark(name, opts = {}) {
    const e = new PerformanceMark(kPrivate, String(name), "mark", opts?.startTime ?? N.now(), 0, opts?.detail ?? null);
    if (perfEntries.length < 10000) perfEntries.push(e);
    return e;
  }
  measure(name, start = undefined, end = undefined) {
    const t = (x, d) => (typeof x === "number" ? x : typeof x === "string" ? (perfEntries.findLast((e) => e.name === x)?.startTime ?? 0) : d);
    let s, e2, detail = null;
    if (start && typeof start === "object") { s = t(start.start, 0); e2 = t(start.end, N.now()); detail = start.detail ?? null; }
    else { s = t(start, 0); e2 = t(end, N.now()); }
    const m = new PerformanceMeasure(kPrivate, String(name), "measure", s, e2 - s, detail);
    if (perfEntries.length < 10000) perfEntries.push(m);
    return m;
  }
  getEntries() { return [...perfEntries]; }
  getEntriesByName(n, type = undefined) { return perfEntries.filter((e) => e.name === n && (type === undefined || e.entryType === type)); }
  getEntriesByType(type) { return perfEntries.filter((e) => e.entryType === type); }
  clearMarks(n = undefined) { for (let i = perfEntries.length - 1; i >= 0; i--) if (perfEntries[i].entryType === "mark" && (n === undefined || perfEntries[i].name === n)) perfEntries.splice(i, 1); }
  clearMeasures(n = undefined) { for (let i = perfEntries.length - 1; i >= 0; i--) if (perfEntries[i].entryType === "measure" && (n === undefined || perfEntries[i].name === n)) perfEntries.splice(i, 1); }
}
brand(Performance, "Performance");
const performance = new Performance(kPrivate);

// ------------------------------------------------------------------------------- Blob/File
const kBytes = Symbol("bytes");
class Blob {
  #bytes; #type;
  constructor(parts = [], options = {}) {
    const chunks = [];
    let n = 0;
    const endings = options?.endings === "native" ? "native" : "transparent";
    for (const p of parts) {
      let b;
      if (p instanceof Blob) b = p.#bytes;
      else if (isTypedArray(p) || p instanceof DataView || isArrayBuffer(p)) b = copyBytes(p);
      else { let s = usvString(p); if (endings === "native") s = s.replace(/\r\n|\r/g, "\n"); b = N.utf8Encode(s); }
      chunks.push(b); n += b.length;
    }
    const all = new Uint8Array(n);
    let o = 0;
    for (const c of chunks) { all.set(c, o); o += c.length; }
    this.#bytes = all;
    const t = options?.type === undefined ? "" : String(options.type);
    this.#type = /[^\x20-\x7e]/.test(t) ? "" : t.toLowerCase();
  }
  static _fromBytes(b, type) { const x = new Blob([], { type }); x.#bytes = b; return x; }
  static _bytes(x) { return x.#bytes; }
  get size() { return this.#bytes.length; }
  get type() { return this.#type; }
  slice(start = 0, end = this.size, type = "") {
    const n = this.size;
    const rel = (x) => (x < 0 ? MathMax(n + x, 0) : MathMin(x, n));
    const s = rel(Math.trunc(Number(start) || 0)), e = rel(Math.trunc(Number(end) || 0));
    return Blob._fromBytes(this.#bytes.slice(s, MathMax(s, e)), String(type).toLowerCase());
  }
  async text() { return N.utf8Decode(this.#bytes, false); }
  async arrayBuffer() { return this.#bytes.slice().buffer; }
  async bytes() { return this.#bytes.slice(); }
  stream() {
    const b = this.#bytes;
    let off = 0;
    return new ReadableStream({
      type: "bytes",
      pull(c) {
        if (off >= b.length) { c.close(); return; }
        c.enqueue(b.slice(off, off + 65536)); off += 65536;
      },
    });
  }
  [kInspect](insp) { return `Blob ${insp({ size: this.size, type: this.type })}`; }
}
const blobFromBytes = Blob._fromBytes, blobBytes = Blob._bytes;
delete Blob._fromBytes; delete Blob._bytes;
brand(Blob, "Blob");
const blobClone = (b) => (b instanceof File ? new File([b], b.name, { type: b.type, lastModified: b.lastModified }) : blobFromBytes(blobBytes(b), b.type));
class File extends Blob {
  #name; #lm;
  constructor(parts, name, options = {}) {
    if (arguments.length < 2) throw new TypeError("File requires 2 arguments");
    super(parts, options);
    this.#name = usvString(name);
    this.#lm = options?.lastModified === undefined ? Date.now() : Number(options.lastModified);
  }
  get name() { return this.#name; }
  get lastModified() { return this.#lm; }
  get webkitRelativePath() { return ""; }
}
brand(File, "File");

// ------------------------------------------------------------------------------- Streams
// Compact implementation of WHATWG Streams (default readers/writers; byte streams behave like
// default streams; no BYOB readers). See NOTES.md for the known differences.
const resolved = (v) => PromiseResolve(v);
function deferred() { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }
function markHandled(p) { PromiseThen(p, undefined, () => {}); return p; }
function sizeAlg(strategy) {
  const s = strategy?.size;
  return typeof s === "function" ? (c) => { const n = Number(ReflectApply(s, undefined, [c])); if (!(n >= 0) || n === Infinity) throw new RangeError("invalid chunk size"); return n; } : () => 1;
}
function hwmOf(strategy, def) {
  const h = strategy?.highWaterMark;
  if (h === undefined) return def;
  const n = Number(h);
  if (Number.isNaN(n) || n < 0) throw new RangeError("Invalid highWaterMark");
  return n;
}

const kRS = Symbol("rs");
class ReadableStreamDefaultController {
  constructor(key) { if (key !== kPrivate) illegal(); }
  get desiredSize() { return rsDesired(this[kRS]); }
  enqueue(chunk = undefined) { rsEnqueue(this[kRS], chunk); }
  close() { rsCloseReq(this[kRS]); }
  error(e = undefined) { rsError(this[kRS], e); }
  get byobRequest() { return null; }
}
class ReadableByteStreamController extends ReadableStreamDefaultController {
  enqueue(chunk) {
    if (!(isTypedArray(chunk) || chunk instanceof DataView)) throw new TypeError("chunk must be an ArrayBufferView");
    if (chunk.byteLength === 0) throw new TypeError("chunk must not be empty");
    rsEnqueue(this[kRS], chunk);
  }
}

function rsDesired(s) {
  if (s.state === "errored") return null;
  if (s.state === "closed") return 0;
  return s.hwm - s.queueSize;
}
function rsEnqueue(s, chunk) {
  if (s.closeRequested || s.state !== "readable") throw new TypeError("The stream is not in a state that permits enqueue");
  const r = s.reader;
  if (r && r.requests.length > 0) {
    r.requests.shift().resolve({ value: chunk, done: false });
  } else {
    let size;
    try { size = s.size(chunk); } catch (e) { rsError(s, e); throw e; }
    s.queue.push([chunk, size]);
    s.queueSize += size;
  }
  rsPullIfNeeded(s);
}
function rsCloseReq(s) {
  if (s.closeRequested || s.state !== "readable") throw new TypeError("The stream is not in a state that permits close");
  s.closeRequested = true;
  if (s.queue.length === 0) rsClose(s);
}
function rsClose(s) {
  if (s.state !== "readable") return;
  s.state = "closed";
  const r = s.reader;
  if (r) {
    for (const q of r.requests.splice(0)) q.resolve({ value: undefined, done: true });
    r._closed.resolve(undefined);
  }
}
function rsError(s, e) {
  if (s.state !== "readable") return;
  s.state = "errored";
  s.storedError = e;
  s.queue = []; s.queueSize = 0;
  const r = s.reader;
  if (r) {
    for (const q of r.requests.splice(0)) q.reject(e);
    r._closed.reject(e);
    markHandled(r._closed.promise);
  }
}
function rsPullIfNeeded(s) {
  if (!s.started || s.closeRequested || s.state !== "readable" || !s.source.pull) return;
  const want = (s.reader && s.reader.requests.length > 0) || rsDesired(s) > 0;
  if (!want) return;
  if (s.pulling) { s.pullAgain = true; return; }
  s.pulling = true;
  let p;
  try { p = resolved(ReflectApply(s.source.pull, s.source, [s.controller])); } catch (e) { p = Promise.reject(e); }
  PromiseThen(p, () => {
    s.pulling = false;
    if (s.pullAgain) { s.pullAgain = false; rsPullIfNeeded(s); }
  }, (e) => rsError(s, e));
}
function rsCancel(s, reason) {
  s.disturbed = true;
  if (s.state === "closed") return resolved(undefined);
  if (s.state === "errored") return Promise.reject(s.storedError);
  s.queue = []; s.queueSize = 0;
  rsClose(s);
  let p;
  try { p = resolved(s.source.cancel ? ReflectApply(s.source.cancel, s.source, [reason]) : undefined); } catch (e) { p = Promise.reject(e); }
  return PromiseThen(p, () => undefined);
}

class ReadableStreamDefaultReader {
  constructor(stream) {
    if (!(stream instanceof ReadableStream)) throw new TypeError("Argument 1 is not a ReadableStream");
    const s = stream[kRS];
    if (s.reader) throw new TypeError("ReadableStream is locked");
    this[kRS] = s;
    this.requests = [];
    this.closed = deferred();
    s.reader = this;
    if (s.state === "closed") this._closed.resolve(undefined);
    else if (s.state === "errored") { this._closed.reject(s.storedError); markHandled(this._closed.promise); }
  }
  get closed() { return this._closed?.promise; }
  set closed(d) { this._closed = d; }
  read() {
    const s = this[kRS];
    if (!s) return Promise.reject(new TypeError("Reader has no stream (lock released)"));
    s.disturbed = true;
    if (s.state === "closed") return resolved({ value: undefined, done: true });
    if (s.state === "errored") return Promise.reject(s.storedError);
    if (s.queue.length > 0) {
      const [chunk, size] = s.queue.shift();
      s.queueSize -= size;
      if (s.queue.length === 0) s.queueSize = 0;
      if (s.closeRequested && s.queue.length === 0) rsClose(s);
      else rsPullIfNeeded(s);
      return resolved({ value: chunk, done: false });
    }
    const d = deferred();
    this.requests.push(d);
    rsPullIfNeeded(s);
    return d.promise;
  }
  cancel(reason = undefined) {
    const s = this[kRS];
    if (!s) return Promise.reject(new TypeError("Reader has no stream"));
    return rsCancel(s, reason);
  }
  releaseLock() {
    const s = this[kRS];
    if (!s) return;
    const e = new TypeError("Reader was released");
    for (const q of this.requests.splice(0)) q.reject(e);
    if (s.state === "readable") this._closed.reject(e); else this._closed = { promise: Promise.reject(e) };
    markHandled(this._closed.promise);
    s.reader = null;
    this[kRS] = null;
  }
}
// keep the internals non-enumerable so inspect/structuredClone do not see them
for (const k of ["requests", "_closed"]) defineProperty(ReadableStreamDefaultReader.prototype, k, { writable: true, value: undefined });
class ReadableStreamBYOBReader {
  constructor() { throw new TypeError("BYOB readers are not supported by tsbox-js"); }
}

class ReadableStream {
  constructor(source = undefined, strategy = undefined) {
    source = source ?? {};
    const bytes = source.type === "bytes";
    if (source.type !== undefined && !bytes) throw new TypeError(`Invalid type: ${source.type}`);
    const s = {
      state: "readable", queue: [], queueSize: 0, reader: null, disturbed: false, storedError: undefined,
      started: false, pulling: false, pullAgain: false, closeRequested: false, source,
      hwm: hwmOf(strategy, bytes ? 0 : 1), size: bytes ? (c) => c.byteLength : sizeAlg(strategy), controller: null,
    };
    defineProperty(this, kRS, { value: s });
    const c = new (bytes ? ReadableByteStreamController : ReadableStreamDefaultController)(kPrivate);
    defineProperty(c, kRS, { value: s });
    s.controller = c;
    let p;
    try { p = resolved(source.start ? ReflectApply(source.start, source, [c]) : undefined); } catch (e) { throw e; }
    PromiseThen(p, () => { s.started = true; rsPullIfNeeded(s); }, (e) => rsError(s, e));
  }
  get locked() { return !!this[kRS].reader; }
  cancel(reason = undefined) {
    if (this.locked) return Promise.reject(new TypeError("ReadableStream is locked"));
    return rsCancel(this[kRS], reason);
  }
  getReader(options = undefined) {
    if (options?.mode === "byob") return new ReadableStreamBYOBReader(this);
    return new ReadableStreamDefaultReader(this);
  }
  pipeThrough(transform, options = {}) {
    if (!transform || !(transform.writable instanceof WritableStream) || !(transform.readable instanceof ReadableStream)) throw new TypeError("invalid transform stream");
    markHandled(this.pipeTo(transform.writable, options));
    return transform.readable;
  }
  pipeTo(dest, options = {}) {
    if (this.locked) return Promise.reject(new TypeError("ReadableStream is locked"));
    if (!(dest instanceof WritableStream)) return Promise.reject(new TypeError("Argument 1 is not a WritableStream"));
    if (dest.locked) return Promise.reject(new TypeError("WritableStream is locked"));
    const { preventClose = false, preventAbort = false, preventCancel = false, signal } = options ?? {};
    const reader = this.getReader();
    const writer = dest.getWriter();
    return (async () => {
      let abortErr;
      const onAbort = () => { abortErr = signal.reason; };
      if (signal) { if (signal.aborted) onAbort(); else signal.addEventListener("abort", onAbort, { once: true }); }
      try {
        for (;;) {
          if (abortErr !== undefined) throw abortErr;
          await writer.ready;
          let r;
          try { r = await reader.read(); } catch (e) {
            if (!preventAbort) await writer.abort(e).catch(() => {});
            throw e;
          }
          if (r.done) {
            if (!preventClose) await writer.close();
            return;
          }
          try { await writer.write(r.value); } catch (e) {
            if (!preventCancel) await reader.cancel(e).catch(() => {});
            throw e;
          }
        }
      } catch (e) {
        if (abortErr !== undefined && e === abortErr) {
          if (!preventAbort) await writer.abort(e).catch(() => {});
          if (!preventCancel) await reader.cancel(e).catch(() => {});
        }
        throw e;
      } finally {
        if (signal) signal.removeEventListener("abort", onAbort);
        try { reader.releaseLock(); } catch { /* ignore */ }
        try { writer.releaseLock(); } catch { /* ignore */ }
      }
    })();
  }
  tee() {
    const reader = this.getReader();
    let reading = false, c1, c2, canceled1 = false, canceled2 = false, r1, r2;
    const cancelDone = deferred();
    const pull = () => {
      if (reading) return resolved(undefined);
      reading = true;
      return PromiseThen(reader.read(), ({ value, done }) => {
        reading = false;
        if (done) { if (!canceled1) c1.close(); if (!canceled2) c2.close(); cancelDone.resolve(undefined); return; }
        if (!canceled1) c1.enqueue(value);
        if (!canceled2) c2.enqueue(value);
      }, (e) => { c1.error(e); c2.error(e); cancelDone.resolve(undefined); });
    };
    const mk = (i) => new ReadableStream({
      start(c) { if (i === 1) c1 = c; else c2 = c; },
      pull,
      cancel(reason) {
        if (i === 1) { canceled1 = true; r1 = reason; } else { canceled2 = true; r2 = reason; }
        if (canceled1 && canceled2) PromiseThen(reader.cancel([r1, r2]), cancelDone.resolve, cancelDone.reject);
        return cancelDone.promise;
      },
    });
    return [mk(1), mk(2)];
  }
  values(options = undefined) {
    const reader = this.getReader();
    const preventCancel = !!options?.preventCancel;
    const it = {
      next() { return PromiseThen(reader.read(), (r) => { if (r.done) reader.releaseLock(); return r; }); },
      return(value) {
        if (!preventCancel) { const p = reader.cancel(value); reader.releaseLock(); return PromiseThen(p, () => ({ value, done: true })); }
        reader.releaseLock();
        return resolved({ value, done: true });
      },
      [SymbolAsyncIterator]() { return this; },
    };
    setPrototypeOf(it, AsyncIteratorPrototype);
    return it;
  }
  [SymbolAsyncIterator](options = undefined) { return this.values(options); }
  static from(iterable) {
    if (iterable instanceof ReadableStream) return iterable;
    const it = typeof iterable?.[SymbolAsyncIterator] === "function" ? iterable[SymbolAsyncIterator]() : iterable?.[SymbolIterator]?.();
    if (!it) throw new TypeError("ReadableStream.from: argument is not iterable");
    return new ReadableStream({
      async pull(c) { const r = await it.next(); if (r.done) c.close(); else c.enqueue(r.value); },
      async cancel(reason) { if (typeof it.return === "function") await it.return(reason); },
    }, { highWaterMark: 0 });
  }
}
const AsyncIteratorPrototype = getPrototypeOf(getPrototypeOf((async function* () {})()).constructor.prototype ?? {}) ?? Object.prototype;

const kWS = Symbol("ws");
class WritableStreamDefaultController {
  constructor(key) { if (key !== kPrivate) illegal(); }
  get signal() { return this[kWS].abortController.signal; }
  error(e = undefined) { if (this[kWS].state === "writable") wsError(this[kWS], e); }
}
function wsDesired(s) { return s.state === "writable" ? s.hwm - s.queueSize : s.state === "closed" ? 0 : null; }
function wsUpdateBackpressure(s) {
  const w = s.writer;
  if (!w || s.state !== "writable") return;
  const bp = wsDesired(s) <= 0;
  if (bp && !w.bp) { w._r = deferred(); w.bp = true; }
  else if (!bp && w.bp) { w.bp = false; w._r.resolve(undefined); }
}
function wsError(s, e) {
  if (s.state === "errored") return;
  s.state = "errored";
  s.storedError = e;
  for (const q of s.queue.splice(0)) q.reject(e);
  s.queueSize = 0;
  if (s.closeReq) { s.closeReq.reject(e); s.closeReq = null; }
  const w = s.writer;
  if (w) {
    w._c.reject(e); markHandled(w._c.promise);
    if (!w.bp) w._r = deferred();
    w._r.reject(e); markHandled(w._r.promise);
  }
}
function wsAdvance(s) {
  if (!s.started || s.inFlight || s.state !== "writable") return;
  if (s.queue.length === 0) {
    if (s.closeReq) {
      s.inFlight = true;
      let p;
      try { p = resolved(s.sink.close ? ReflectApply(s.sink.close, s.sink, []) : undefined); } catch (e) { p = Promise.reject(e); }
      PromiseThen(p, () => {
        s.inFlight = false;
        s.state = "closed";
        s.closeReq.resolve(undefined); s.closeReq = null;
        if (s.writer) s.writer._c.resolve(undefined);
      }, (e) => { s.inFlight = false; wsError(s, e); });
    }
    return;
  }
  const q = s.queue[0];
  s.inFlight = true;
  let p;
  try { p = resolved(s.sink.write ? ReflectApply(s.sink.write, s.sink, [q.chunk, s.controller]) : undefined); } catch (e) { p = Promise.reject(e); }
  PromiseThen(p, () => {
    s.inFlight = false;
    s.queue.shift();
    s.queueSize -= q.size;
    q.resolve(undefined);
    wsUpdateBackpressure(s);
    wsAdvance(s);
  }, (e) => { s.inFlight = false; wsError(s, e); });
}
function wsAbort(s, reason) {
  if (s.state === "closed" || s.state === "errored") return resolved(undefined);
  s.abortController.abort(reason);
  wsError(s, reason);
  let p;
  try { p = resolved(s.sink.abort ? ReflectApply(s.sink.abort, s.sink, [reason]) : undefined); } catch (e) { p = Promise.reject(e); }
  return PromiseThen(p, () => undefined);
}

class WritableStreamDefaultWriter {
  constructor(stream) {
    if (!(stream instanceof WritableStream)) throw new TypeError("Argument 1 is not a WritableStream");
    const s = stream[kWS];
    if (s.writer) throw new TypeError("WritableStream is locked");
    defineProperty(this, kWS, { value: s, writable: true });
    defineProperty(this, "_c", { value: deferred(), writable: true });
    defineProperty(this, "_r", { value: deferred(), writable: true });
    defineProperty(this, "bp", { value: false, writable: true });
    s.writer = this;
    if (s.state === "closed") this._c.resolve(undefined);
    if (s.state === "errored") { this._c.reject(s.storedError); markHandled(this._c.promise); this._r.reject(s.storedError); markHandled(this._r.promise); }
    else { this.bp = false; this._r.resolve(undefined); wsUpdateBackpressure(s); }
  }
  get closed() { return this._c.promise; }
  set closed(d) { this._c = d; }
  get ready() { return this._r.promise; }
  set ready(d) { this._r = d; }
  get desiredSize() { const s = this[kWS]; if (!s) throw new TypeError("Writer released"); return wsDesired(s); }
  write(chunk = undefined) {
    const s = this[kWS];
    if (!s) return Promise.reject(new TypeError("Writer released"));
    if (s.state === "errored") return Promise.reject(s.storedError);
    if (s.state !== "writable" || s.closeReq) return Promise.reject(new TypeError("The stream is closing or closed"));
    let size;
    try { size = s.size(chunk); } catch (e) { wsError(s, e); return Promise.reject(e); }
    const d = deferred();
    s.queue.push({ chunk, size, resolve: d.resolve, reject: d.reject });
    s.queueSize += size;
    wsUpdateBackpressure(s);
    wsAdvance(s);
    return d.promise;
  }
  close() {
    const s = this[kWS];
    if (!s) return Promise.reject(new TypeError("Writer released"));
    if (s.state !== "writable" || s.closeReq) return Promise.reject(new TypeError("The stream is closed or closing"));
    const d = deferred();
    s.closeReq = d;
    if (this.bp) { this.bp = false; this._r.resolve(undefined); }
    wsAdvance(s);
    return d.promise;
  }
  abort(reason = undefined) {
    const s = this[kWS];
    if (!s) return Promise.reject(new TypeError("Writer released"));
    return wsAbort(s, reason);
  }
  releaseLock() {
    const s = this[kWS];
    if (!s) return;
    const e = new TypeError("Writer was released");
    if (s.state === "writable") { this._c.reject(e); } else this._c = { promise: Promise.reject(e) };
    markHandled(this._c.promise);
    s.writer = null;
    this[kWS] = null;
  }
}
class WritableStream {
  constructor(sink = undefined, strategy = undefined) {
    sink = sink ?? {};
    if (sink.type !== undefined) throw new RangeError("Invalid type");
    const s = {
      state: "writable", queue: [], queueSize: 0, writer: null, storedError: undefined, started: false, inFlight: false,
      closeReq: null, sink, hwm: hwmOf(strategy, 1), size: sizeAlg(strategy), abortController: new AbortController(), controller: null,
    };
    defineProperty(this, kWS, { value: s });
    const c = new WritableStreamDefaultController(kPrivate);
    defineProperty(c, kWS, { value: s });
    s.controller = c;
    let p;
    try { p = resolved(sink.start ? ReflectApply(sink.start, sink, [c]) : undefined); } catch (e) { throw e; }
    PromiseThen(p, () => { s.started = true; wsAdvance(s); }, (e) => wsError(s, e));
  }
  get locked() { return !!this[kWS].writer; }
  getWriter() { return new WritableStreamDefaultWriter(this); }
  abort(reason = undefined) {
    if (this.locked) return Promise.reject(new TypeError("WritableStream is locked"));
    return wsAbort(this[kWS], reason);
  }
  close() {
    if (this.locked) return Promise.reject(new TypeError("WritableStream is locked"));
    const w = this.getWriter();
    const p = w.close();
    w.releaseLock();
    return p;
  }
}

class TransformStreamDefaultController {
  constructor(key) { if (key !== kPrivate) illegal(); }
  get desiredSize() { return this._rc.desiredSize; }
  enqueue(chunk = undefined) { this._rc.enqueue(chunk); }
  error(e = undefined) { try { this._rc.error(e); } catch { /* ignore */ } this._ws.error?.(e); }
  terminate() { try { this._rc.close(); } catch { /* already closed */ } }
}
class TransformStream {
  constructor(transformer = undefined, writableStrategy = undefined, readableStrategy = undefined) {
    transformer = transformer ?? {};
    const tc = new TransformStreamDefaultController(kPrivate);
    let startDone;
    const started = new Promise((r) => { startDone = r; });
    let wsController;
    const readable = new ReadableStream({
      start(c) { defineProperty(tc, "_rc", { value: c }); return started; },
      cancel(reason) { if (transformer.cancel) return ReflectApply(transformer.cancel, transformer, [reason]); },
    }, readableStrategy ?? { highWaterMark: 0 });
    const writable = new WritableStream({
      start(c) { wsController = c; defineProperty(tc, "_ws", { value: c }); return started; },
      write(chunk) {
        if (transformer.transform) return ReflectApply(transformer.transform, transformer, [chunk, tc]);
        tc.enqueue(chunk);
      },
      async close() {
        if (transformer.flush) await ReflectApply(transformer.flush, transformer, [tc]);
        try { tc._rc.close(); } catch { /* terminated */ }
      },
      abort(reason) { try { tc._rc.error(reason); } catch { /* ignore */ } },
    }, writableStrategy);
    defineProperty(this, "_r", { value: readable });
    defineProperty(this, "_w", { value: writable });
    let p;
    try { p = resolved(transformer.start ? ReflectApply(transformer.start, transformer, [tc]) : undefined); } catch (e) { throw e; }
    PromiseThen(p, () => startDone(), (e) => { startDone(); tc.error(e); });
    void wsController;
  }
  get readable() { return this._r; }
  get writable() { return this._w; }
}

class CountQueuingStrategy {
  #h;
  constructor(init) { this.#h = Number(init?.highWaterMark); }
  get highWaterMark() { return this.#h; }
  get size() { return () => 1; }
}
class ByteLengthQueuingStrategy {
  #h;
  constructor(init) { this.#h = Number(init?.highWaterMark); }
  get highWaterMark() { return this.#h; }
  get size() { return (c) => c.byteLength; }
}
class TextEncoderStream extends TransformStream {
  constructor() {
    const enc = new TextEncoder();
    let pendingHigh = "";
    super({
      transform(chunk, c) {
        let s = pendingHigh + String(chunk);
        pendingHigh = "";
        const last = s.charCodeAt(s.length - 1);
        if (last >= 0xd800 && last <= 0xdbff) { pendingHigh = s.slice(-1); s = s.slice(0, -1); }
        if (s) c.enqueue(enc.encode(s));
      },
      flush(c) { if (pendingHigh) c.enqueue(enc.encode("�")); },
    });
  }
  get encoding() { return "utf-8"; }
}
class TextDecoderStream extends TransformStream {
  #d;
  constructor(label = "utf-8", options = {}) {
    const d = new TextDecoder(label, options);
    super({
      transform(chunk, c) { const s = d.decode(chunk, { stream: true }); if (s) c.enqueue(s); },
      flush(c) { const s = d.decode(); if (s) c.enqueue(s); },
    });
    this.#d = d;
  }
  get encoding() { return this.#d.encoding; }
  get fatal() { return this.#d.fatal; }
  get ignoreBOM() { return this.#d.ignoreBOM; }
}
function zTransform(format, decompress) {
  format = String(format);
  if (format !== "gzip" && format !== "deflate" && format !== "deflate-raw") throw new TypeError(`Unsupported compression format: '${format}'`);
  let id = 0;
  return {
    start() { id = N.zNew(format, decompress); },
    transform(chunk, c) { const out = N.zWrite(id, toBytes(chunk, "BufferSource"), false); if (out.length) c.enqueue(out); },
    flush(c) { const out = N.zWrite(id, new Uint8Array(0), true); if (out.length) c.enqueue(out); },
    cancel() { N.zClose(id); },
  };
}
class CompressionStream extends TransformStream {
  constructor(format) { super(zTransform(format, false)); }
}
class DecompressionStream extends TransformStream {
  constructor(format) { super(zTransform(format, true)); }
}

// ----------------------------------------------------------------- Headers/Request/Response
const tokenRe = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
function normValue(v) { return String(v).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g, ""); }
class Headers {
  #list = [];
  #guard = "none";
  constructor(init = undefined) {
    if (init === undefined || init === null) return;
    if (init instanceof Headers) { for (const [k, v] of init.#list) this.#list.push([k, v]); return; }
    if (typeof init[SymbolIterator] === "function") {
      for (const pair of init) { const p = [...pair]; if (p.length !== 2) throw new TypeError("Header pair must have exactly two items"); this.append(p[0], p[1]); }
    } else if (typeof init === "object") {
      for (const k of objectKeys(init)) this.append(k, init[k]);
    } else throw new TypeError("Invalid headers init");
  }
  static _guard(h, gd) { h.#guard = gd; }
  #check(name, value) {
    if (!tokenRe.test(name)) throw new TypeError(`Invalid header name: "${name}"`);
    if (value !== undefined && /[\0\r\n]/.test(value)) throw new TypeError(`Invalid header value for "${name}"`);
    if (this.#guard === "immutable") throw new TypeError("Headers are immutable");
  }
  append(name, value) {
    name = String(name); value = normValue(value);
    this.#check(name, value);
    this.#list.push([name.toLowerCase(), value]);
  }
  delete(name) { name = String(name); this.#check(name); const l = name.toLowerCase(); this.#list = this.#list.filter(([k]) => k !== l); }
  get(name) {
    name = String(name); if (!tokenRe.test(name)) throw new TypeError(`Invalid header name: "${name}"`);
    const l = name.toLowerCase(); const v = this.#list.filter(([k]) => k === l).map(([, x]) => x);
    return v.length ? v.join(", ") : null;
  }
  getSetCookie() { return this.#list.filter(([k]) => k === "set-cookie").map(([, v]) => v); }
  has(name) { name = String(name); if (!tokenRe.test(name)) throw new TypeError(`Invalid header name: "${name}"`); const l = name.toLowerCase(); return this.#list.some(([k]) => k === l); }
  set(name, value) {
    name = String(name); value = normValue(value);
    this.#check(name, value);
    const l = name.toLowerCase();
    const i = this.#list.findIndex(([k]) => k === l);
    if (i < 0) this.#list.push([l, value]);
    else { this.#list[i][1] = value; this.#list = this.#list.filter(([k], j) => j <= i || k !== l); }
  }
  *entries() {
    const names = [...new Set(this.#list.map(([k]) => k))].sort();
    for (const n of names) {
      if (n === "set-cookie") { for (const v of this.getSetCookie()) yield [n, v]; }
      else yield [n, this.get(n)];
    }
  }
  *keys() { for (const [k] of this.entries()) yield k; }
  *values() { for (const [, v] of this.entries()) yield v; }
  [SymbolIterator]() { return this.entries(); }
  forEach(cb, thisArg = undefined) { for (const [k, v] of this.entries()) ReflectApply(cb, thisArg, [v, k, this]); }
  [kInspect](insp) { return `Headers ${insp(Object.fromEntries(this.entries()))}`; }
}
const setHeadersGuard = Headers._guard; delete Headers._guard;
brand(Headers, "Headers");

class FormData {
  #list = [];
  constructor(form = undefined) { if (form !== undefined) throw new TypeError("FormData: form elements are not supported"); }
  #entry(name, value, filename) {
    name = usvString(name);
    if (value instanceof Blob) {
      if (!(value instanceof File) || filename !== undefined) value = new File([value], filename !== undefined ? usvString(filename) : value instanceof File ? value.name : "blob", { type: value.type });
    } else value = usvString(value);
    return [name, value];
  }
  append(name, value, filename = undefined) { this.#list.push(this.#entry(name, value, filename)); }
  delete(name) { name = usvString(name); this.#list = this.#list.filter(([k]) => k !== name); }
  get(name) { name = usvString(name); const e = this.#list.find(([k]) => k === name); return e ? e[1] : null; }
  getAll(name) { name = usvString(name); return this.#list.filter(([k]) => k === name).map(([, v]) => v); }
  has(name) { name = usvString(name); return this.#list.some(([k]) => k === name); }
  set(name, value, filename = undefined) {
    const e = this.#entry(name, value, filename);
    const i = this.#list.findIndex(([k]) => k === e[0]);
    if (i < 0) this.#list.push(e);
    else { this.#list[i] = e; this.#list = this.#list.filter(([k], j) => j <= i || k !== e[0]); }
  }
  *entries() { for (const e of [...this.#list]) yield [e[0], e[1]]; }
  *keys() { for (const [k] of this.entries()) yield k; }
  *values() { for (const [, v] of this.entries()) yield v; }
  [SymbolIterator]() { return this.entries(); }
  forEach(cb, thisArg = undefined) { for (const [k, v] of this.entries()) ReflectApply(cb, thisArg, [v, k, this]); }
}
brand(FormData, "FormData");

function multipart(fd) {
  const boundary = "----tsboxFormBoundary" + crypto.randomUUID().replace(/-/g, "");
  const parts = [];
  const esc = (s) => s.replace(/\n/g, "%0A").replace(/\r/g, "%0D").replace(/"/g, "%22");
  for (const [k, v] of fd) {
    if (typeof v === "string") parts.push(`--${boundary}\r\nContent-Disposition: form-data; name="${esc(k)}"\r\n\r\n${v.replace(/\r(?!\n)|(?<!\r)\n/g, "\r\n")}\r\n`);
    else { parts.push(`--${boundary}\r\nContent-Disposition: form-data; name="${esc(k)}"; filename="${esc(v.name)}"\r\nContent-Type: ${v.type || "application/octet-stream"}\r\n\r\n`); parts.push(v); parts.push("\r\n"); }
  }
  parts.push(`--${boundary}--\r\n`);
  return [new Blob(parts), `multipart/form-data; boundary=${boundary}`];
}

/** Body state: { bytes: Uint8Array|null, stream: ReadableStream|null, used } */
function extractBody(body) {
  if (body === null || body === undefined) return [null, null];
  if (typeof body === "string") return [{ bytes: N.utf8Encode(body), stream: null }, "text/plain;charset=UTF-8"];
  if (body instanceof URLSearchParams) return [{ bytes: N.utf8Encode(body.toString()), stream: null }, "application/x-www-form-urlencoded;charset=UTF-8"];
  if (body instanceof Blob) return [{ bytes: blobBytes(body), stream: null }, body.type || null];
  if (body instanceof FormData) { const [b, ct] = multipart(body); return [{ bytes: blobBytes(b), stream: null }, ct]; }
  if (isTypedArray(body) || body instanceof DataView || isArrayBuffer(body)) return [{ bytes: copyBytes(body), stream: null }, null];
  if (body instanceof ReadableStream) { if (body.locked || body[kRS].disturbed) throw new TypeError("ReadableStream is locked or disturbed"); return [{ bytes: null, stream: body }, null]; }
  return [{ bytes: N.utf8Encode(String(body)), stream: null }, "text/plain;charset=UTF-8"];
}
const kBody = Symbol("body");
const kHeaders = Symbol("headers");
async function consumeBody(o) {
  const b = o[kBody];
  if (!b) return new Uint8Array(0);
  if (b.used) throw new TypeError("Body already consumed");
  b.used = true;
  if (b.bytes) return b.bytes;
  const chunks = [];
  let n = 0;
  for await (const c of b.stream) { const u = toBytes(c); chunks.push(u); n += u.length; }
  const out = new Uint8Array(n);
  let off = 0;
  for (const c of chunks) { out.set(c, off); off += c.length; }
  return out;
}
const bodyMixin = {
  get body() {
    const b = this[kBody];
    if (!b) return null;
    if (!b.stream) { const bytes = b.bytes; b.stream = new ReadableStream({ type: "bytes", start(c) { if (bytes.length) c.enqueue(bytes.slice()); c.close(); } }); }
    return b.stream;
  },
  get bodyUsed() { const b = this[kBody]; return !!b && (b.used || (b.stream ? b.stream[kRS].disturbed : false)); },
  async arrayBuffer() { return (await consumeBody(this)).slice().buffer; },
  async bytes() { return (await consumeBody(this)).slice(); },
  async text() { return N.utf8Decode(await consumeBody(this), false); },
  async json() { return JSON.parse(N.utf8Decode(await consumeBody(this), false)); },
  async blob() { return blobFromBytes((await consumeBody(this)).slice(), this[kHeaders].get("content-type") ?? ""); },
  async formData() {
    const ct = this[kHeaders].get("content-type") ?? "";
    const text = N.utf8Decode(await consumeBody(this), false);
    if (!ct.startsWith("application/x-www-form-urlencoded")) throw new TypeError("formData(): only application/x-www-form-urlencoded is supported");
    const fd = new FormData();
    for (const [k, v] of formParse(text)) fd.append(k, v);
    return fd;
  },
};
function mixBody(cls) {
  for (const k of getOwnPropertyNames(bodyMixin)) defineProperty(cls.prototype, k, getOwnPropertyDescriptor(bodyMixin, k));
}
function cloneBodyInto(src, dst) {
  const b = src[kBody];
  if (!b) return;
  if (b.used) throw new TypeError("Body already consumed");
  if (b.bytes && !b.stream) { dst[kBody] = { bytes: b.bytes, stream: null, used: false }; return; }
  const [a, c] = src.body.tee();
  b.stream = a;
  dst[kBody] = { bytes: null, stream: c, used: false };
}

class Response {
  constructor(body = null, init = {}) {
    const status = init?.status === undefined ? 200 : Number(init.status);
    if (!(status >= 200 && status <= 599) || !Number.isInteger(status)) throw new RangeError(`The status provided (${init.status}) is outside the range [200, 599].`);
    const headers = new Headers(init?.headers);
    defineProperty(this, kHeaders, { value: headers });
    defineProperty(this, kPrivate, { value: { status, statusText: init?.statusText === undefined ? "" : String(init.statusText), type: "default", url: "", redirected: false } });
    const [b, ct] = extractBody(body);
    if (b && (status === 204 || status === 205 || status === 304)) throw new TypeError("Response with null body status cannot have body");
    defineProperty(this, kBody, { value: b ? { ...b, used: false } : null, writable: true });
    if (ct && !headers.has("content-type")) headers.set("content-type", ct);
  }
  get status() { return this[kPrivate].status; }
  get statusText() { return this[kPrivate].statusText; }
  get ok() { return this.status >= 200 && this.status <= 299; }
  get headers() { return this[kHeaders]; }
  get type() { return this[kPrivate].type; }
  get url() { return this[kPrivate].url; }
  get redirected() { return this[kPrivate].redirected; }
  clone() {
    const r = new Response(null, { status: this.status === 204 ? 200 : this.status, statusText: this.statusText, headers: this.headers });
    if (this.status === 204) r[kPrivate].status = 204;
    cloneBodyInto(this, r);
    return r;
  }
  static error() { const r = new Response(null, { status: 200 }); r[kPrivate].status = 0; r[kPrivate].type = "error"; setHeadersGuard(r.headers, "immutable"); return r; }
  static redirect(url, status = 302) {
    if (![301, 302, 303, 307, 308].includes(status)) throw new RangeError("Invalid redirect status");
    return new Response(null, { status, headers: { location: new URL(url).href } });
  }
  static json(data, init = {}) {
    const s = JSONStringify(data);
    if (s === undefined) throw new TypeError("Value is not JSON serializable");
    const r = new Response(s, init);
    r.headers.set("content-type", "application/json");
    return r;
  }
  [kInspect](insp) { return `Response ${insp({ body: this.body, bodyUsed: this.bodyUsed, headers: this.headers, ok: this.ok, redirected: this.redirected, status: this.status, statusText: this.statusText, url: this.url })}`; }
}
mixBody(Response);
brand(Response, "Response");

const methods = new Set(["DELETE", "GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH"]);
class Request {
  constructor(input, init = {}) {
    let url, method = "GET", headers, body = null, signal;
    if (input instanceof Request) {
      url = input.url; method = input.method; headers = new Headers(input.headers); signal = input.signal;
      if (input[kBody] && init?.body === undefined) { const tmp = {}; cloneBodyInto(input, tmp); body = tmp[kBody]; input[kBody].used = true; }
    } else {
      url = new URL(String(input)).href;
      headers = new Headers();
    }
    if (init?.method !== undefined) {
      const m = String(init.method);
      if (!tokenRe.test(m)) throw new TypeError(`Invalid method: ${m}`);
      const u = m.toUpperCase();
      method = methods.has(u) ? u : m;
      if (u === "CONNECT" || u === "TRACE" || u === "TRACK") throw new TypeError(`Forbidden method: ${m}`);
    }
    if (init?.headers !== undefined) headers = new Headers(init.headers);
    defineProperty(this, kHeaders, { value: headers });
    let ct = null;
    if (init?.body !== undefined && init.body !== null) {
      if (method === "GET" || method === "HEAD") throw new TypeError("Request with GET/HEAD method cannot have body.");
      const [b, c] = extractBody(init.body);
      body = { ...b, used: false }; ct = c;
    }
    if (ct && !headers.has("content-type")) headers.set("content-type", ct);
    defineProperty(this, kBody, { value: body, writable: true });
    const ac = new AbortController();
    const s = init?.signal ?? signal;
    if (s) { if (s.aborted) ac.abort(s.reason); else s.addEventListener("abort", () => ac.abort(s.reason), { once: true }); }
    defineProperty(this, kPrivate, { value: { url, method, signal: ac.signal, redirect: init?.redirect ?? "follow", credentials: init?.credentials ?? "same-origin", mode: init?.mode ?? "cors", cache: init?.cache ?? "default", referrer: "about:client", integrity: init?.integrity ?? "", keepalive: !!init?.keepalive } });
  }
  get url() { return this[kPrivate].url; }
  get method() { return this[kPrivate].method; }
  get headers() { return this[kHeaders]; }
  get signal() { return this[kPrivate].signal; }
  get redirect() { return this[kPrivate].redirect; }
  get credentials() { return this[kPrivate].credentials; }
  get mode() { return this[kPrivate].mode; }
  get cache() { return this[kPrivate].cache; }
  get referrer() { return this[kPrivate].referrer; }
  get integrity() { return this[kPrivate].integrity; }
  get keepalive() { return this[kPrivate].keepalive; }
  get destination() { return ""; }
  clone() {
    const r = new Request(this.url, { method: this.method, headers: this.headers, signal: this.signal, redirect: this.redirect });
    cloneBodyInto(this, r);
    return r;
  }
  [kInspect](insp) { return `Request ${insp({ method: this.method, url: this.url, headers: this.headers, bodyUsed: this.bodyUsed })}`; }
}
mixBody(Request);
brand(Request, "Request");

// --------------------------------------------------------------------- MessageChannel
const kPort = Symbol("port");
class MessagePort extends EventTarget {
  constructor(key) { if (key !== kPrivate) illegal(); super(); defineProperty(this, kPort, { value: { other: null, started: false, closed: false, queue: [] } }); }
  postMessage(message, transfer = []) {
    const st = this[kPort];
    if (st.closed) return;
    const opts = ArrayIsArray(transfer) ? { transfer } : transfer;
    const data = structuredClone(message, opts);
    const other = st.other;
    if (!other || other[kPort].closed) return;
    other[kPort].queue.push(data);
    portFlush(other);
  }
  start() { const st = this[kPort]; if (st.started) return; st.started = true; portFlush(this); }
  close() { const st = this[kPort]; st.closed = true; if (st.other) st.other[kPort].other = null; st.other = null; }
}
defineHandler(MessagePort.prototype, "message");
defineHandler(MessagePort.prototype, "messageerror");
function portFlush(p) {
  const st = p[kPort];
  if (!st.started || st.queue.length === 0 || st.scheduled) return;
  st.scheduled = true;
  setTimeout(() => {
    st.scheduled = false;
    while (st.queue.length && st.started && !st.closed) p.dispatchEvent(new MessageEvent("message", { data: st.queue.shift() }));
  }, 0);
}
class MessageChannel {
  #p1 = new MessagePort(kPrivate);
  #p2 = new MessagePort(kPrivate);
  constructor() { this.#p1[kPort].other = this.#p2; this.#p2[kPort].other = this.#p1; }
  get port1() { return this.#p1; }
  get port2() { return this.#p2; }
}

// ------------------------------------------------------------------------------ console
let groupIndent = "";
function printErr(s) { N.writeErr(s + "\n"); }
const counts = new Map();
const timersC = new Map();
function fmtArgs(args) {
  // printf-style substitutions in the first string argument
  if (typeof args[0] === "string" && args.length > 1 && /%[sdifoOc%]/.test(args[0])) {
    let i = 1;
    const first = args[0].replace(/%([sdifoOc%])/g, (m, c) => {
      if (c === "%") return "%";
      if (i >= args.length) return m;
      const a = args[i++];
      switch (c) {
        case "s": return typeof a === "string" ? a : inspect(a, { depth: 2 });
        case "d": case "i": return typeof a === "bigint" ? `${a}n` : String(c === "i" ? Math.trunc(Number(a)) : Number(a));
        case "f": return String(Number(a));
        case "o": case "O": return inspect(a, { depth: 4 });
        case "c": return "";
      }
      return m;
    });
    args = [first, ...args.slice(i)];
  }
  return args.map((a) => (typeof a === "string" ? a : inspect(a, { depth: 4 }))).join(" ");
}
function renderTable(data, columns) {
  if (data === null || typeof data !== "object") return fmtArgs([data]);
  const rows = data instanceof Map ? [...data.entries()].map(([k, v]) => [k, v]) : objectKeys(data).map((k) => [k, data[k]]);
  const cols = [];
  let hasValues = false;
  for (const [, v] of rows) {
    if (v !== null && typeof v === "object") { for (const k of objectKeys(v)) if (!cols.includes(k)) cols.push(k); }
    else hasValues = true;
  }
  const useCols = columns ? [...columns] : cols;
  const header = ["(idx)", ...useCols, ...(hasValues ? ["Values"] : [])];
  const cell = (x) => (x === undefined ? "" : typeof x === "string" ? x : inspect(x, { depth: 1 }));
  const body = rows.map(([k, v]) => [cell(k), ...useCols.map((c) => (v !== null && typeof v === "object" ? cell(v[c]) : "")), ...(hasValues ? [v !== null && typeof v === "object" ? "" : cell(v)] : [])]);
  const w = header.map((h, i) => MathMax(h.length, ...body.map((r) => r[i].length)));
  const line = (l, m, r) => l + w.map((n) => "─".repeat(n + 2)).join(m) + r;
  const row = (r) => "│" + r.map((c, i) => " " + c + " ".repeat(w[i] - c.length) + " ").join("│") + "│";
  return [line("┌", "┬", "┐"), row(header), line("├", "┼", "┤"), ...body.map(row), line("└", "┴", "┘")].join("\n");
}
const console = {};
const logTo = (level) => function (...args) { printErr(groupIndent + fmtArgs(args)); };
for (const k of ["log", "info", "debug", "warn", "error"]) console[k] = logTo(k);
defineProperties(console, {
  trace: { value: function trace(...args) { const e = {}; ErrorCaptureStackTrace(e, trace); console.error(fmtArgs(["Trace" + (args.length ? ": " + fmtArgs(args) : "")]) + String(e.stack).replace(/^Error\n?/, "\n")); }, writable: true, enumerable: true, configurable: true },
  assert: { value: function assert(cond = false, ...args) { if (!cond) console.error(args.length ? "Assertion failed: " + fmtArgs(args) : "Assertion failed"); }, writable: true, enumerable: true, configurable: true },
  dir: { value: function dir(obj, opts = {}) { console.log(inspect(obj, { depth: opts?.depth ?? 2 })); }, writable: true, enumerable: true, configurable: true },
  dirxml: { value: function dirxml(...a) { console.log(...a); }, writable: true, enumerable: true, configurable: true },
  table: { value: function table(data, columns) { console.log(renderTable(data, columns)); }, writable: true, enumerable: true, configurable: true },
  group: { value: function group(...a) { if (a.length) console.log(...a); groupIndent += "  "; }, writable: true, enumerable: true, configurable: true },
  groupCollapsed: { value: function groupCollapsed(...a) { console.group(...a); }, writable: true, enumerable: true, configurable: true },
  groupEnd: { value: function groupEnd() { groupIndent = groupIndent.slice(2); }, writable: true, enumerable: true, configurable: true },
  count: { value: function count(label = "default") { label = String(label); const n = (counts.get(label) ?? 0) + 1; counts.set(label, n); console.info(`${label}: ${n}`); }, writable: true, enumerable: true, configurable: true },
  countReset: { value: function countReset(label = "default") { counts.delete(String(label)); }, writable: true, enumerable: true, configurable: true },
  time: { value: function time(label = "default") { timersC.set(String(label), N.now()); }, writable: true, enumerable: true, configurable: true },
  timeLog: { value: function timeLog(label = "default", ...a) { label = String(label); const t = timersC.get(label); if (t === undefined) return console.warn(`Timer '${label}' does not exist`); console.info(`${label}: ${(N.now() - t).toFixed(1)}ms`, ...a); }, writable: true, enumerable: true, configurable: true },
  timeEnd: { value: function timeEnd(label = "default") { label = String(label); const t = timersC.get(label); if (t === undefined) return console.warn(`Timer '${label}' does not exist`); timersC.delete(label); console.info(`${label}: ${(N.now() - t).toFixed(1)}ms`); }, writable: true, enumerable: true, configurable: true },
  timeStamp: { value: function timeStamp() {}, writable: true, enumerable: true, configurable: true },
  profile: { value: function profile() {}, writable: true, enumerable: true, configurable: true },
  profileEnd: { value: function profileEnd() {}, writable: true, enumerable: true, configurable: true },
  clear: { value: function clear() {}, writable: true, enumerable: true, configurable: true },
});
defineProperty(console, SymbolToStringTag, { value: "console", configurable: true });

// ------------------------------------------------------------------------------ globals
const navigator = create({}, {
  userAgent: { value: "tsbox-js", enumerable: true },
  hardwareConcurrency: { value: 1, enumerable: true },
  language: { value: "en-US", enumerable: true },
  languages: { value: freeze(["en-US"]), enumerable: true },
  [SymbolToStringTag]: { value: "Navigator" },
});

globalET = new EventTarget();
// The global object behaves like an EventTarget (addEventListener("unhandledrejection", ...) etc.).
defineGlobal("addEventListener", function addEventListener(t, cb, o) { etAdd(globalET, t, cb, o); });
defineGlobal("removeEventListener", function removeEventListener(t, cb, o) { etRemove(globalET, t, cb, o); });
defineGlobal("dispatchEvent", function dispatchEvent(ev) { if (!(ev instanceof Event)) throw new TypeError("Argument 1 is not an Event"); return etDispatch(globalET, ev, g); });

const globals = {
  console, setTimeout, setInterval, clearTimeout, clearInterval, queueMicrotask, reportError, structuredClone,
  atob, btoa, DOMException, Event, EventTarget, CustomEvent, ErrorEvent, PromiseRejectionEvent, MessageEvent, CloseEvent, ProgressEvent,
  AbortController, AbortSignal, TextEncoder, TextDecoder, TextEncoderStream, TextDecoderStream, URL, URLSearchParams,
  Blob, File, FormData, Headers, Request, Response,
  ReadableStream, ReadableStreamDefaultReader, ReadableStreamBYOBReader, ReadableStreamDefaultController, ReadableByteStreamController,
  WritableStream, WritableStreamDefaultWriter, WritableStreamDefaultController, TransformStream, TransformStreamDefaultController,
  ByteLengthQueuingStrategy, CountQueuingStrategy, CompressionStream, DecompressionStream,
  MessageChannel, MessagePort, Crypto, SubtleCrypto, CryptoKey, Performance, PerformanceEntry, PerformanceMark, PerformanceMeasure,
};
for (const k of objectKeys(globals)) defineGlobal(k, globals[k]);
defineProperty(g, "crypto", { get() { return crypto; }, set(v) { defineProperty(g, "crypto", { value: v, writable: true, configurable: true }); }, configurable: true, enumerable: true });
defineGlobal("performance", performance, true);
defineGlobal("navigator", navigator);
defineGlobal("self", g, true);
// Removed capabilities: shared memory between threads (none exist here) and WebAssembly (also in init(), see there; code generation for wasm is denied by the host callback as well).
delete g.SharedArrayBuffer;
delete g.WebAssembly;
if (typeof Atomics === "object") { delete Atomics.wait; }

// --------------------------------------------------------------------------- init
let unloadFns = [];
let unloaded = false;
function runUnload() {
  if (unloaded) return;
  unloaded = true;
  try { etDispatch(globalET, new Event("unload"), g); } catch { /* ignore */ }
  for (const fn of unloadFns) { try { fn(); } catch (e) { printErr("error in unload handler: " + formatForStderr(e)); } }
}
let stdinCb = null;
// N.setCallbacks runs in init(): the startup snapshot must not contain Rust-held global handles

let initDone = false;
return function init(args, version) {
  if (initDone) throw new TypeError("init called twice");
  initDone = true;
  // V8 re-installs WebAssembly when it deserializes a context from the startup snapshot: remove it (again) here
  delete g.WebAssembly; delete g.SharedArrayBuffer;
  if (typeof Atomics === "object") { delete Atomics.wait; }
  N.setCallbacks(onTimer, (chunk) => { if (stdinCb) stdinCb(chunk); }, onError, runUnload);
  timeOrigin = N.timeOrigin();
  args = freeze(ArraySlice(args));
  let readStarted = false;
  const host = freeze({
    __proto__: null,
    name: String(version),
    args,
    write(b) { N.write(b); },
    startRead(onData, onErr) {
      if (readStarted) throw new TypeError("startRead called twice");
      readStarted = true;
      stdinCb = (chunk) => onData(chunk);
      void onErr;
      N.readStart();
      return freeze({ __proto__: null, ref() { N.readRef(true); }, unref() { N.readRef(false); } });
    },
    exit(code) { runUnload(); N.exit(Number(code) | 0); throw new Error("unreachable"); },
    setExitCode(code) { N.setExitCode(Number(code) | 0); },
    getExitCode() { return N.getExitCode(); },
    unrefTimer(id) { unrefTimer(id); },
    memoryUsage() { const m = N.heapStats(); return { heapUsed: m[0], heapTotal: m[1], external: m[2] }; },
    inspect(v, depth) { return inspect(v, { depth }); },
    onUncaught(fn) { if (typeof fn === "function") uncaughtFn = fn; },
    redirectStdout(sink) { void sink; /* there is no stdout object for script code in this runtime */ },
    onUnload(fn) { if (typeof fn === "function") ArrayPush(unloadFns, fn); },
  });
  defineProperty(g, "__tsboxHost", { value: host, writable: false, enumerable: false, configurable: true });
};
})
