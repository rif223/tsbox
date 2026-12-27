// Raw bytes bypassing the frame protocol (node:fs on fd 1): protocol violation, init ends the script.
// Runtime-neutral: a runtime without node:fs has no raw path to fd 1; the script then says so and ends normally.
const fs: { writeSync?: (fd: number, s: string) => void } | null = await import(["node", "fs"].join(":")).then(
  (m) => m.default ?? m,
  () => null,
);
if (fs?.writeSync) fs.writeSync(1, "not a frame\n");
else console.log("RAWSTDOUT no raw write path");
setTimeout(() => {}, 2000);
