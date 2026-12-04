# Health checks

The [watchdog](./limits#watchdog) only notices a **blocked** event loop. A script whose loop still runs but that no
longer does its work – a lost websocket, a stuck queue – needs a **health check**.

## Register a handler

```ts
import { health } from "@tsbox/core";

health(() => ws.connected || "websocket disconnected");
```

| The handler … | Result |
|---|---|
| returns nothing or `true` | healthy |
| returns `false` | failed |
| returns a string | failed – the string is the reason |
| throws | failed – the error message is the reason |
| does not answer within the timeout | failed |

The handler may be `async`. A later call of `health()` replaces it; the returned function removes it. The handler
does **not** keep the script alive.

## Configure the check

::: code-group

```bash [CLI]
tsbox run bot.ts --driver gvisor --restart on-failure \
  --health-interval 30s --health-timeout 5s --health-retries 3 \
  --health-start-period 1m --on-unhealthy restart
```

```jsonc [tsbox.json]
"scripts": {
  "main": {
    "entry": "bot.ts",
    "health": {
      "interval": "30s",
      "timeout": "5s",
      "retries": 3,
      "startPeriod": "1m",
      "onUnhealthy": "restart"
    }
  }
}
```

```go [Go]
Health: &tsbox.HealthCheck{
	Interval:    30 * time.Second,
	Timeout:     5 * time.Second,
	Retries:     3,
	StartPeriod: time.Minute,
	OnUnhealthy: tsbox.HealthActionRestart,
},
```

:::

| Setting | Default | Meaning |
|---|---|---|
| `interval` | `30s` (min 1s) | how often the handler is called |
| `timeout` | `5s` (≤ interval) | a check without an answer within this time fails |
| `retries` | `3` (1 – 100) | failed checks in a row until the script is `unhealthy` |
| `startPeriod` | `0` | failures within this time after the start do not count |
| `onUnhealthy` | `none` | `none`: only report; `restart`: end the script |

Any `--health-*` flag turns the check on. Without configuration, a script that registers a handler is checked
with the defaults and only reported.

## What happens when a script is unhealthy

- `tsbox ps` shows it, e.g. `running (unhealthy)`; `tsbox inspect` has the details
  (`state`, `failingStreak`, `lastCheck`, `lastError`).
- The event `script_unhealthy` is emitted (detail = reason); one passed check emits `script_healthy`.
- Metrics: `tsbox_script_healthy` and `tsbox_script_health_failing_streak`.
- With `onUnhealthy: restart` the script is ended with the reason `unhealthy` – this counts as a **failure**:
  the restart policy, backoff and circuit breaker apply, and `tsbox run` exits with `137`.

Health states: `starting` (no verdict yet), `healthy`, `unhealthy`, `none` (configured, but the script registered
no handler).

## Check now

```bash
tsbox health bot
tsbox health --script main --json bot
```

runs the checks of a running box immediately and shows result, time to answer, health and reason per script. The
exit code is `0` only if every script passed. The check counts like a scheduled one; an open probe is awaited
rather than a second one sent.

| API | Go |
|---|---|
| `POST /v1/boxes/{name}/health?script=` | `Box.CheckHealth(ctx, script)`, `client.CheckHealth(ctx, name, script)` |

Result per script: `ok`, `fail`, `none` (no handler) or `not_running`.
