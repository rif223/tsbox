# @tsbox/cron

Run code on schedules the **operator** grants – the script cannot schedule anything itself.

```bash
tsbox run -d --name jobs --driver gvisor --sdk cron \
  --grant 'cron:schedule=nightly=0 3 * * *' \
  --grant 'cron:schedule=@every 5m' \
  --sdk-config cron:timezone=Europe/Berlin \
  jobs.ts
```

```ts
import { cron } from "@tsbox/cron";

cron.on("nightly", async () => {
  await cleanup();
});

cron.on("@every 5m", (t) => console.log("late by", t.at - t.scheduled, "ms"));

cron.on("*", (t) => console.log("tick", t.name));   // every schedule
```

## API

```ts
interface Tick {
  name: string;        // the part before "=" in the grant, otherwise the expression
  schedule: string;
  scheduled: number;   // when it was due (ms since the epoch)
  at: number;          // when the event was sent
}

const cron: {
  /** Calls handler for every tick of one schedule (by name), or of all schedules with "*". */
  on(name: string, handler: (t: Tick) => void | Promise<void>): () => void;
  /** The granted schedules and their next runs. */
  schedules(): Promise<{ schedules: { name: string; schedule: string; next?: number }[]; timezone: string }>;
};
```

A subscription keeps the script running. Errors thrown by a handler are logged, not fatal.

## Schedules

Grant: `cron:schedule=[name=]expression` – at most 32 per box. Without a name, the expression is the name.

| Expression | Meaning |
|---|---|
| `0 3 * * *` | 5 fields: minute hour day month weekday – with `*`, lists, ranges, steps and names |
| `*/15 9-17 * * mon-fri` | every 15 min during office hours |
| `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly` | shortcuts |
| `@every 30s` | fixed interval (at least 1 s), counted from when the session opened |

Invalid schedules are refused **when the box is created**, not at the first tick.

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `timezone` | `UTC` | IANA time zone of the expressions, e.g. `Europe/Berlin` |

## Behaviour

- Ticks come from the host's clock.
- Runs missed while the host slept or the script was not running are **not** repeated.

## Limits

| Method | Rate | Burst | Concurrency |
|---|---|---|---|
| `next` (`schedules()`) | 5/s | 10 | 2 |
