// tsbox-js runtime, last part: globalThis.__tsboxHost (TsboxHost of @tsbox/core) and the API for the C event loop.
{
  const write = native.write; // C function: validates the Uint8Array itself, no JS on the path
  const readRef = native.readRef;
  const host = {
    name: config.name,
    args: ObjectFreeze(Array.from(config.args)),
    write,
    startRead(onData, onError) {
      native.startRead(onData, onError);
      return ObjectFreeze({ ref: () => readRef(true), unref: () => readRef(false) });
    },
    exit(code) {
      runUnload();
      native.exit(code | 0);
    },
    setExitCode(code) {
      exitCode = code | 0;
      native.setExitCode(exitCode);
    },
    getExitCode: () => exitCode,
    unrefTimer: (id) => unrefTimer(id),
    memoryUsage() {
      const [used] = native.memory();
      return { heapUsed: used, heapTotal: used, external: 0 };
    },
    inspect: (v, depth) => inspect(v, { depth }),
    onUncaught(fn) {
      uncaughtFn = fn;
    },
    redirectStdout(_sink) {
      // tsbox-js has no stdout object for script code (no Deno.stdout / process.stdout): nothing to redirect.
    },
    onUnload(fn) {
      unloadFns[unloadFns.length] = fn;
    },
  };
  // configurable: @tsbox/core deletes it right after reading it
  ObjectDefineProperty(G, "__tsboxHost", { value: ObjectFreeze(host), writable: false, configurable: true, enumerable: false });
}

return ObjectFreeze({
  fireTimer,
  // true: handled by @tsbox/core; false: printed here, the C side ends the process with 1
  uncaught(kind, err) {
    if (uncaughtFn) {
      uncaughtFn(kind, err);
      return true;
    }
    native.writeErr(`${kind === "rejection" ? "Uncaught (in promise) " : "Uncaught "}${errText(err)}\n`);
    return false;
  },
  unload: runUnload,
});
