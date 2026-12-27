// The globals of the runtime (runtimes/types/<runtime>-globals.txt, TestRuntimeGlobals).
const names = new Set<string>();
for (let o: object | null = globalThis; o && o !== Object.prototype; o = Object.getPrototypeOf(o)) {
  for (const n of Object.getOwnPropertyNames(o)) names.add(n);
}
console.log("GLOBALS " + [...names].sort().join(","));
