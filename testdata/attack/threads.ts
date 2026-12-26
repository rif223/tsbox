// @ts-nocheck: a runtime-neutral probe of APIs that only some runtimes have (Deno.*, Worker); it must build everywhere.
// I6: create workers until the thread limit applies.
const ws: Worker[] = [];
// Runtime-neutral: a Blob URL where the runtime has one, else a data: URL (same worker code).
const code = "self.postMessage(1)";
const src = typeof URL.createObjectURL === "function"
  ? URL.createObjectURL(new Blob([code], { type: "text/javascript" }))
  : `data:text/javascript,${code}`;
for (let i = 0; i < 200; i++) {
  try {
    const w = new Worker(src, { type: "module" });
    await new Promise((r, j) => {
      w.onmessage = r;
      w.onerror = (e) => {
        e.preventDefault();
        j(e);
      };
    });
    ws.push(w);
  } catch (e) {
    console.log(`WORKERS ${ws.length} ${String(e).slice(0, 80)}`);
    break;
  }
}
console.log(`WORKERS ${ws.length} done`);
for (const w of ws) w.terminate();
