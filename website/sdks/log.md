# @tsbox/log

Structured log lines with a level and fields. The fields are appended to the line as JSON.

```bash
tsbox run app.ts --driver gvisor --sdk log
```

```ts
import { log } from "@tsbox/log";

log.info("order created", { id: 42, total: 19.99 });
log.warn("slow response", { ms: 1830 });
log.error("payment failed", { id: 42, code: "card_declined" });
log.debug("cache miss", { key: "user:7" });
```

## API

```ts
type Fields = Record<string, string | number | boolean | null>;

const log: {
  debug(msg: string, fields?: Fields): void;
  info(msg: string, fields?: Fields): void;
  warn(msg: string, fields?: Fields): void;
  error(msg: string, fields?: Fields): void;
};
```

Calls are fire-and-forget: they never throw and do not need to be awaited.

## Limits

| Method | Rate | Burst | Concurrency | Max params |
|---|---|---|---|---|
| `write` | 50/s | 200 | 32 | 16 KiB |

The general [log rate](/guide/limits#log-rate) of the script (20 lines/s, burst 100) applies as well.

## `console.log` vs. `@tsbox/log`

| | `console.*` | `@tsbox/log` |
|---|---|---|
| Needs `--sdk` | no | `--sdk log` |
| Level | `log`/`info` → info, `debug`, `warn`, `error` | explicit |
| Fields | in the message text | structured |
| Counts as SDK call (metrics) | no | yes |
