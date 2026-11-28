// Health check test script. params: mode (string | false | throw | hang | nohandler), okFirst (passed checks
// before the failures), failFor (failed checks, then passed again; default: fail for ever).
import { health, keepAlive, ready, script } from "@tsbox/core";

const p = (script.params ?? {}) as { mode?: string; okFirst?: number; failFor?: number };
keepAlive();
let n = 0;
if (p.mode !== "nohandler") {
  health(async () => {
    n++;
    const okFirst = p.okFirst ?? 0;
    if (n <= okFirst) return;
    if (p.failFor !== undefined && n > okFirst + p.failFor) return true;
    switch (p.mode) {
      case "hang":
        await new Promise(() => {});
        return;
      case "false":
        return false;
      case "throw":
        throw new Error("db down");
      default:
        return "queue full";
    }
  });
}
ready();
console.log("HEALTH started");
