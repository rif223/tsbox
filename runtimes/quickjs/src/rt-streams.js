// tsbox-js runtime, part 2: WHATWG Streams (simplified, lazily created on first use).
// Covers ReadableStream (default + simple BYOB reader), WritableStream, TransformStream, queuing strategies,
// TextEncoderStream/TextDecoderStream, async iteration, tee, pipeTo/pipeThrough, ReadableStream.from.
// Simplifications (documented in NOTES.md): TransformStream applies no backpressure towards the writable side.
defineLazy(["ReadableStream", "WritableStream", "TransformStream", "ReadableStreamDefaultReader", "ReadableStreamBYOBReader",
  "WritableStreamDefaultWriter", "ReadableStreamDefaultController", "WritableStreamDefaultController",
  "TransformStreamDefaultController", "CountQueuingStrategy", "ByteLengthQueuingStrategy", "TextEncoderStream",
  "TextDecoderStream"], () => {
  const RS = new WeakMap(); // ReadableStream -> state
  const WS = new WeakMap(); // WritableStream -> state
  const ctorKey = {};
  const markHandled = (p) => (p.catch(() => {}), p);
  const deferred = () => {
    let resolve, reject;
    const promise = new Promise((a, b) => ((resolve = a), (reject = b)));
    return { promise, resolve, reject };
  };
  const hwmOf = (strategy, def) => {
    const h = strategy?.highWaterMark === undefined ? def : Number(strategy.highWaterMark);
    if (Number.isNaN(h) || h < 0) throw new RangeError("highWaterMark must be a non-negative number");
    return h;
  };

  // ------------------------------------------------------------ readable
  class ReadableStreamDefaultController {
    #s;
    constructor(key, s) {
      if (key !== ctorKey) throw new TypeError("Illegal constructor");
      this.#s = s;
    }
    get desiredSize() { return desired(this.#s); }
    get byobRequest() { return null; }
    enqueue(chunk) { rsEnqueue(this.#s, chunk); }
    close() {
      const s = this.#s;
      if (s.closeRequested || s.state !== "readable") throw new TypeError("stream is not readable");
      s.closeRequested = true;
      if (!s.queue.length) finishClose(s);
    }
    error(e) { rsError(this.#s, e); }
  }
  const desired = (s) => (s.state === "errored" ? null : s.state === "closed" ? 0 : s.hwm - s.qsize);
  function rsEnqueue(s, chunk) {
    if (s.closeRequested || s.state !== "readable") throw new TypeError("stream is closed or errored");
    if (s.reads.length) {
      s.reads.shift().resolve({ value: chunk, done: false });
    } else {
      let size;
      try {
        size = s.byte ? chunk.byteLength : Number(s.size(chunk));
        if (!(size >= 0) || size === Infinity) throw new RangeError("invalid chunk size");
      } catch (e) {
        rsError(s, e);
        throw e;
      }
      s.queue.push({ chunk, size });
      s.qsize += size;
    }
    callPull(s);
  }
  function finishClose(s) {
    if (s.state !== "readable") return;
    s.state = "closed";
    for (const r of s.reads.splice(0)) r.resolve({ value: undefined, done: true });
    s.closed.resolve();
  }
  function rsError(s, e) {
    if (s.state !== "readable") return;
    s.state = "errored";
    s.error = e;
    s.queue = [];
    s.qsize = 0;
    for (const r of s.reads.splice(0)) r.reject(e);
    s.closed.reject(e);
  }
  function callPull(s) {
    if (!s.started || s.state !== "readable" || s.closeRequested) return;
    if (!(s.reads.length > 0 || desired(s) > 0)) return;
    if (s.pulling) {
      s.pullAgain = true;
      return;
    }
    s.pulling = true;
    let p;
    try {
      p = Promise.resolve(s.source.pull ? s.source.pull.call(s.source, s.ctrl) : undefined);
    } catch (e) {
      p = Promise.reject(e);
    }
    p.then(() => {
      s.pulling = false;
      if (s.pullAgain) {
        s.pullAgain = false;
        callPull(s);
      }
    }, (e) => rsError(s, e));
  }
  function rsRead(s) {
    s.disturbed = true;
    if (s.state === "closed") return Promise.resolve({ value: undefined, done: true });
    if (s.state === "errored") return Promise.reject(s.error);
    if (s.queue.length) {
      const { chunk, size } = s.queue.shift();
      s.qsize -= size;
      if (s.closeRequested && !s.queue.length) finishClose(s);
      else callPull(s);
      return Promise.resolve({ value: chunk, done: false });
    }
    const d = deferred();
    s.reads.push(d);
    callPull(s);
    return d.promise;
  }
  function rsCancel(s, reason) {
    s.disturbed = true;
    if (s.state === "closed") return Promise.resolve();
    if (s.state === "errored") return Promise.reject(s.error);
    s.queue = [];
    s.qsize = 0;
    finishClose(s);
    try {
      return Promise.resolve(s.source.cancel ? s.source.cancel.call(s.source, reason) : undefined).then(() => undefined);
    } catch (e) {
      return Promise.reject(e);
    }
  }

  class ReadableStreamDefaultReader {
    #s;
    #closed;
    constructor(stream) {
      const s = RS.get(stream);
      if (!s) throw new TypeError("not a ReadableStream");
      if (s.reader) throw new TypeError("ReadableStream is locked");
      s.reader = this;
      this.#s = s;
      this.#closed = s.closed.promise;
    }
    get closed() { return this.#closed; }
    read() {
      if (!this.#s) return Promise.reject(new TypeError("reader released"));
      return rsRead(this.#s);
    }
    cancel(reason) {
      if (!this.#s) return Promise.reject(new TypeError("reader released"));
      return rsCancel(this.#s, reason);
    }
    releaseLock() {
      const s = this.#s;
      if (!s) return;
      for (const r of s.reads.splice(0)) r.reject(new TypeError("reader released"));
      s.reader = null;
      if (s.state === "readable") {
        // a fresh closed promise for the next reader; this reader's one rejects
        this.#closed = markHandled(Promise.reject(new TypeError("reader released")));
        const old = s.closed;
        s.closed = deferred();
        markHandled(s.closed.promise);
        old.resolve = old.reject = () => {};
      }
      this.#s = null;
    }
  }

  // BYOB reader over the same queue: copies chunk bytes into the caller's view.
  const toBytes = (v) => (v instanceof Uint8Array ? v : new Uint8Array(v.buffer, v.byteOffset, v.byteLength));
  class ReadableStreamBYOBReader {
    #r;
    #st;
    constructor(stream) {
      if (!RS.get(stream)?.byte) throw new TypeError("BYOB readers need a byte stream (type: 'bytes')");
      this.#r = new ReadableStreamDefaultReader(stream);
      this.#st = RS.get(stream);
    }
    get closed() { return this.#r.closed; }
    async read(view) {
      if (!ArrayBuffer.isView(view) || !view.byteLength) throw new TypeError("read(view): a non-empty ArrayBufferView is required");
      const Ctor = view.constructor;
      const per = Ctor.BYTES_PER_ELEMENT ?? 1;
      const dst = new Uint8Array(view.buffer, view.byteOffset, view.byteLength);
      const st = this.#st;
      const head = st.queue[0];
      if (head && toBytes(head.chunk).length > dst.length) {
        // partial read: take bytes from the head chunk in place (the stream may already be close-requested)
        const src = toBytes(head.chunk);
        let n = dst.length - (dst.length % per) || dst.length;
        dst.set(src.subarray(0, n));
        head.chunk = src.slice(n);
        head.size -= n;
        st.qsize -= n;
        return { value: new Ctor(view.buffer, view.byteOffset, Math.floor(n / per)), done: false };
      }
      const { value, done } = await this.#r.read();
      if (done) return { value: new Ctor(view.buffer, view.byteOffset, 0), done: true };
      const src = toBytes(value);
      let n = Math.min(src.length, dst.length);
      dst.set(src.subarray(0, n));
      if (n < src.length) {
        st.queue.unshift({ chunk: src.slice(n), size: src.length - n });
        st.qsize += src.length - n;
      }
      return { value: new Ctor(view.buffer, view.byteOffset, Math.floor(n / per)), done: false };
    }
    cancel(reason) { return this.#r.cancel(reason); }
    releaseLock() { this.#r.releaseLock(); }
  }

  class ReadableStream {
    constructor(source = undefined, strategy = undefined) {
      source = source ?? {};
      const byte = source.type === "bytes";
      if (source.type !== undefined && !byte) throw new RangeError(`unknown stream type ${source.type}`);
      const s = {
        state: "readable", queue: [], qsize: 0, error: undefined, reader: null, reads: [], disturbed: false,
        closeRequested: false, pulling: false, pullAgain: false, started: false, byte,
        hwm: hwmOf(strategy, byte ? 0 : 1), size: typeof strategy?.size === "function" ? strategy.size : () => 1,
        source, closed: deferred(),
      };
      markHandled(s.closed.promise);
      s.ctrl = new ReadableStreamDefaultController(ctorKey, s);
      RS.set(this, s);
      let p;
      try {
        p = Promise.resolve(source.start ? source.start.call(source, s.ctrl) : undefined);
      } catch (e) {
        throw e;
      }
      p.then(() => {
        s.started = true;
        callPull(s);
      }, (e) => rsError(s, e));
    }
    get locked() { return !!RS.get(this).reader; }
    cancel(reason = undefined) {
      const s = RS.get(this);
      if (s.reader) return Promise.reject(new TypeError("ReadableStream is locked"));
      return rsCancel(s, reason);
    }
    getReader(options = undefined) {
      return options?.mode === "byob" ? new ReadableStreamBYOBReader(this) : new ReadableStreamDefaultReader(this);
    }
    tee() {
      const reader = this.getReader();
      let c1, c2, cancel1 = false, cancel2 = false, r1, r2, reading = false;
      const both = deferred();
      const pull = async () => {
        if (reading) return;
        reading = true;
        let res;
        try {
          res = await reader.read();
        } catch (e) {
          c1.error(e);
          c2.error(e);
          return;
        } finally {
          reading = false;
        }
        if (res.done) {
          if (!cancel1) c1.close();
          if (!cancel2) c2.close();
          return;
        }
        if (!cancel1) c1.enqueue(res.value);
        if (!cancel2) c2.enqueue(cancel1 ? res.value : structuredCloneSafe(res.value));
      };
      const s1 = new ReadableStream({ start: (c) => void (c1 = c), pull, cancel: (r) => { cancel1 = true; r1 = r; if (cancel2) both.resolve(reader.cancel([r1, r2])); return both.promise; } });
      const s2 = new ReadableStream({ start: (c) => void (c2 = c), pull, cancel: (r) => { cancel2 = true; r2 = r; if (cancel1) both.resolve(reader.cancel([r1, r2])); return both.promise; } });
      return [s1, s2];
    }
    async pipeTo(dest, options = undefined) {
      const preventClose = !!options?.preventClose, preventAbort = !!options?.preventAbort, preventCancel = !!options?.preventCancel;
      const signal = options?.signal;
      const reader = this.getReader();
      const writer = dest.getWriter();
      let abortErr = null;
      const onAbort = () => {
        abortErr = signal.reason;
      };
      if (signal) {
        if (signal.aborted) abortErr = signal.reason;
        else signal.addEventListener("abort", onAbort, { once: true });
      }
      try {
        for (;;) {
          if (abortErr) {
            if (!preventAbort) await writer.abort(abortErr).catch(() => {});
            if (!preventCancel) await reader.cancel(abortErr).catch(() => {});
            throw abortErr;
          }
          await writer.ready;
          let res;
          try {
            res = await reader.read();
          } catch (e) {
            if (!preventAbort) await writer.abort(e).catch(() => {});
            throw e;
          }
          if (res.done) {
            if (!preventClose) await writer.close();
            return;
          }
          try {
            await writer.write(res.value);
          } catch (e) {
            if (!preventCancel) await reader.cancel(e).catch(() => {});
            throw e;
          }
        }
      } finally {
        signal?.removeEventListener("abort", onAbort);
        reader.releaseLock();
        writer.releaseLock();
      }
    }
    pipeThrough(transform, options = undefined) {
      if (!transform || !(transform.readable instanceof ReadableStream)) throw new TypeError("pipeThrough: { readable, writable } expected");
      markHandled(this.pipeTo(transform.writable, options));
      return transform.readable;
    }
    values(options = undefined) {
      const reader = this.getReader();
      const preventCancel = !!options?.preventCancel;
      const it = {
        async next() {
          const r = await reader.read();
          if (r.done) reader.releaseLock();
          return r;
        },
        async return(value) {
          if (!preventCancel) await reader.cancel(value);
          reader.releaseLock();
          return { value, done: true };
        },
        [Symbol.asyncIterator]() { return this; },
      };
      return it;
    }
    [Symbol.asyncIterator](options) { return this.values(options); }
    static from(iterable) {
      if (iterable instanceof ReadableStream) return iterable;
      const it = iterable[Symbol.asyncIterator] ? iterable[Symbol.asyncIterator]() : iterable[Symbol.iterator]();
      return new ReadableStream({
        async pull(c) {
          const r = await it.next();
          if (r.done) c.close();
          else c.enqueue(await r.value);
        },
        async cancel(reason) {
          await it.return?.(reason);
        },
      }, { highWaterMark: 0 });
    }
  }
  const structuredCloneSafe = (v) => v; // chunks are shared between both branches (like most runtimes for non-byte streams)
  ObjectDefineProperty(ReadableStream.prototype, Symbol.toStringTag, { value: "ReadableStream", configurable: true });

  // ------------------------------------------------------------ writable
  class WritableStreamDefaultController {
    #s;
    constructor(key, s) {
      if (key !== ctorKey) throw new TypeError("Illegal constructor");
      this.#s = s;
    }
    get signal() { return this.#s.abortCtl.signal; }
    error(e) { wsError(this.#s, e); }
  }
  function wsError(s, e) {
    if (s.state === "errored" || s.state === "closed") return;
    s.state = "errored";
    s.error = e;
    for (const w of s.queue.splice(0)) w.d.reject(e);
    s.qsize = 0;
    s.closed.reject(e);
    s.ready.reject(e);
    if (s.readyPending) s.readyPending = false;
  }
  function updateReady(s) {
    if (s.state !== "writable") return;
    const full = s.hwm - s.qsize <= 0;
    if (full && !s.readyPending) {
      s.ready = deferred();
      markHandled(s.ready.promise);
      s.readyPending = true;
    } else if (!full && s.readyPending) {
      s.readyPending = false;
      s.ready.resolve();
    }
  }
  function process(s) {
    if (!s.started || s.inFlight || !s.queue.length || s.state === "errored") return;
    const w = s.queue[0];
    s.inFlight = true;
    let p;
    try {
      if (w.close) p = Promise.resolve(s.sink.close ? s.sink.close.call(s.sink) : undefined);
      else p = Promise.resolve(s.sink.write ? s.sink.write.call(s.sink, w.chunk, s.ctrl) : undefined);
    } catch (e) {
      p = Promise.reject(e);
    }
    p.then(() => {
      s.inFlight = false;
      if (s.state === "errored") return;
      s.queue.shift();
      s.qsize -= w.size;
      w.d.resolve();
      if (w.close) {
        s.state = "closed";
        s.closed.resolve();
        return;
      }
      updateReady(s);
      process(s);
    }, (e) => {
      s.inFlight = false;
      wsError(s, e);
    });
  }
  class WritableStreamDefaultWriter {
    #s;
    constructor(stream) {
      const s = WS.get(stream);
      if (!s) throw new TypeError("not a WritableStream");
      if (s.writer) throw new TypeError("WritableStream is locked");
      s.writer = this;
      this.#s = s;
    }
    get closed() { return this.#s ? this.#s.closed.promise : Promise.reject(new TypeError("writer released")); }
    get ready() { return this.#s ? this.#s.ready.promise : Promise.reject(new TypeError("writer released")); }
    get desiredSize() {
      const s = this.#s;
      if (!s) throw new TypeError("writer released");
      return s.state === "errored" ? null : s.state === "closed" ? 0 : s.hwm - s.qsize;
    }
    write(chunk) {
      const s = this.#s;
      if (!s) return Promise.reject(new TypeError("writer released"));
      if (s.state === "errored") return Promise.reject(s.error);
      if (s.state !== "writable" || s.closing) return Promise.reject(new TypeError("stream is closed"));
      let size;
      try {
        size = Number(s.size(chunk));
      } catch (e) {
        wsError(s, e);
        return Promise.reject(e);
      }
      const d = deferred();
      s.queue.push({ chunk, size, d });
      s.qsize += size;
      updateReady(s);
      process(s);
      return d.promise;
    }
    close() {
      const s = this.#s;
      if (!s) return Promise.reject(new TypeError("writer released"));
      return wsClose(s);
    }
    abort(reason) {
      const s = this.#s;
      if (!s) return Promise.reject(new TypeError("writer released"));
      return wsAbort(s, reason);
    }
    releaseLock() {
      if (!this.#s) return;
      this.#s.writer = null;
      this.#s = null;
    }
  }
  function wsClose(s) {
    if (s.state === "errored") return Promise.reject(s.error);
    if (s.state !== "writable" || s.closing) return Promise.reject(new TypeError("stream is already closing"));
    s.closing = true;
    const d = deferred();
    s.queue.push({ close: true, size: 0, d });
    process(s);
    return d.promise;
  }
  function wsAbort(s, reason) {
    if (s.state === "closed" || s.state === "errored") return Promise.resolve();
    s.abortCtl.abort(reason);
    wsError(s, reason);
    try {
      return Promise.resolve(s.sink.abort ? s.sink.abort.call(s.sink, reason) : undefined).then(() => undefined);
    } catch (e) {
      return Promise.reject(e);
    }
  }
  class WritableStream {
    constructor(sink = undefined, strategy = undefined) {
      sink = sink ?? {};
      const s = {
        state: "writable", queue: [], qsize: 0, inFlight: false, started: false, closing: false, writer: null,
        hwm: hwmOf(strategy, 1), size: typeof strategy?.size === "function" ? strategy.size : () => 1,
        sink, closed: deferred(), ready: deferred(), readyPending: false, abortCtl: new AbortController(),
      };
      markHandled(s.closed.promise);
      s.ready.resolve();
      s.ctrl = new WritableStreamDefaultController(ctorKey, s);
      WS.set(this, s);
      updateReady(s);
      Promise.resolve(sink.start ? sink.start.call(sink, s.ctrl) : undefined).then(() => {
        s.started = true;
        process(s);
      }, (e) => wsError(s, e));
    }
    get locked() { return !!WS.get(this).writer; }
    getWriter() { return new WritableStreamDefaultWriter(this); }
    abort(reason = undefined) {
      const s = WS.get(this);
      if (s.writer) return Promise.reject(new TypeError("WritableStream is locked"));
      return wsAbort(s, reason);
    }
    close() {
      const s = WS.get(this);
      if (s.writer) return Promise.reject(new TypeError("WritableStream is locked"));
      return wsClose(s);
    }
  }
  ObjectDefineProperty(WritableStream.prototype, Symbol.toStringTag, { value: "WritableStream", configurable: true });

  // ------------------------------------------------------------ transform
  class TransformStreamDefaultController {
    #r;
    #t;
    constructor(key, r, t) {
      if (key !== ctorKey) throw new TypeError("Illegal constructor");
      this.#r = r;
      this.#t = t;
    }
    get desiredSize() { return this.#r.c.desiredSize; }
    enqueue(chunk) { this.#r.c.enqueue(chunk); }
    error(e) {
      this.#r.c.error(e);
      this.#t.errorWritable(e);
    }
    terminate() {
      try {
        this.#r.c.close();
      } catch { /* already closed */ }
      this.#t.errorWritable(new TypeError("TransformStream terminated"));
    }
  }
  class TransformStream {
    #readable;
    #writable;
    constructor(transformer = undefined, writableStrategy = undefined, readableStrategy = undefined) {
      transformer = transformer ?? {};
      const r = {};
      let wctrl;
      const t = { errorWritable: (e) => wctrl?.error(e) };
      const ctrl = new TransformStreamDefaultController(ctorKey, r, t);
      this.#readable = new ReadableStream({
        start: (c) => void (r.c = c),
        cancel: (reason) => {
          t.errorWritable(reason);
          return transformer.cancel?.(reason);
        },
      }, readableStrategy ?? { highWaterMark: 0 });
      const started = Promise.resolve().then(() => transformer.start?.(ctrl));
      this.#writable = new WritableStream({
        start: (c) => {
          wctrl = c;
          return started;
        },
        write: async (chunk) => {
          if (transformer.transform) await transformer.transform(chunk, ctrl);
          else ctrl.enqueue(chunk);
        },
        close: async () => {
          await transformer.flush?.(ctrl);
          try {
            r.c.close();
          } catch { /* terminated */ }
        },
        abort: (reason) => {
          r.c.error(reason);
        },
      }, writableStrategy);
    }
    get readable() { return this.#readable; }
    get writable() { return this.#writable; }
  }

  class CountQueuingStrategy {
    #h;
    constructor(init) { this.#h = Number(init.highWaterMark); }
    get highWaterMark() { return this.#h; }
    get size() { return () => 1; }
  }
  class ByteLengthQueuingStrategy {
    #h;
    constructor(init) { this.#h = Number(init.highWaterMark); }
    get highWaterMark() { return this.#h; }
    get size() { return (chunk) => chunk.byteLength; }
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
          if (last >= 0xd800 && last <= 0xdbff) {
            pendingHigh = s.slice(-1);
            s = s.slice(0, -1);
          }
          if (s) c.enqueue(enc.encode(s));
        },
        flush(c) {
          if (pendingHigh) c.enqueue(new Uint8Array([0xef, 0xbf, 0xbd]));
        },
      });
    }
    get encoding() { return "utf-8"; }
  }
  class TextDecoderStream extends TransformStream {
    #d;
    constructor(label = "utf-8", options = undefined) {
      const dec = new TextDecoder(label, options);
      super({
        transform(chunk, c) {
          const s = dec.decode(chunk, { stream: true });
          if (s) c.enqueue(s);
        },
        flush(c) {
          const s = dec.decode();
          if (s) c.enqueue(s);
        },
      });
      this.#d = dec;
    }
    get encoding() { return this.#d.encoding; }
    get fatal() { return this.#d.fatal; }
    get ignoreBOM() { return this.#d.ignoreBOM; }
  }
  return {
    ReadableStream, WritableStream, TransformStream, ReadableStreamDefaultReader, ReadableStreamBYOBReader,
    WritableStreamDefaultWriter, ReadableStreamDefaultController, WritableStreamDefaultController,
    TransformStreamDefaultController, CountQueuingStrategy, ByteLengthQueuingStrategy, TextEncoderStream, TextDecoderStream,
  };
});
