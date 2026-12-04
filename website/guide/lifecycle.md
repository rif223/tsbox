# Restarts and lifecycle

## Restart policies

| Policy | Flag | Restarts when |
|---|---|---|
| `no` (default) | `--restart no` | never |
| `on-failure` | `--restart on-failure` or `on-failure:5` | the script failed: exit code ≠ 0 (`crash`), a limit, `unhealthy`, … – everything except `exit`, `stopped` and `box_shutdown` |
| `always` | `--restart always` | the script ended for any reason while the box is running – also with exit code 0 |

In `tsbox.json` the policy is set per box (`"restart": "on-failure:5"`) and can be overridden per script.

### Backoff and circuit breaker

- Restarts wait **1 s · 2ⁿ⁻¹**, up to **60 s** (`BackoffMin`, `BackoffMax`). In between the script is in state
  `backoff`.
- **Circuit breaker:** after *n* failures within **10 minutes** (`on-failure:n`, default 5) the script is
  `broken` and the event `circuit_open` is emitted. Fix the cause, then start the box again
  (`tsbox restart <box>` or `tsbox update <box>`).
- `integrity` and `protocol` failures **never** restart – the artifact changed or the script wrote invalid bytes,
  both signs of tampering.
- A hung or dead box is **quarantined** (event `box_quarantined`).

With the Go API all values are configurable:

```go
Restart: tsbox.RestartPolicy{
	Mode:        tsbox.RestartOnFailure,
	MaxFailures: 5,                // default 5
	Window:      10 * time.Minute, // default 10 min
	BackoffMin:  time.Second,      // default 1 s
	BackoffMax:  time.Minute,      // default 60 s
},
```

## Box lifecycle

```bash
tsbox run -d --name bot --driver gvisor bot.ts   # create + start in the background
tsbox stop bot          # stop all scripts (grace period -t, default 5s)
tsbox start bot         # start again (rebuilds changed sources)
tsbox restart bot       # stop + start
tsbox rm bot            # remove a stopped box; -f also stops a running one
```

When a box stops, its scripts get the grace period (`-t 10s`) to end before they are killed. Logs and kv data
are kept after `stop`; `rm` deletes logs but keeps kv data (it belongs to the storage area).

### Foreground vs. background

| | `tsbox run` | `tsbox run -d` |
|---|---|---|
| Output | logs and events stream to the terminal | prints the box name |
| Ctrl+C | stops and removes the box (exit 130) | – |
| After the end | the box is removed | the box stays (`ps -a`) unless `--rm` |
| If the connection breaks | the daemon stops the box | – |

## The daemon restores boxes

tsboxd stores each box's specification and its desired state. When tsboxd starts, it loads all boxes and restarts
those whose desired state is "running" **and** whose restart policy is not `no` – rebuilding from the sources.

::: warning Secrets from the environment
Boxes with `env:` secrets cannot be restored automatically, because tsboxd never writes those values to disk.
Start them with `tsbox start <box>` from a shell that has the variables.
:::

## Updating without downtime of the build

```bash
tsbox update bot                       # rebuild from the changed files
tsbox update --mem 256Mi bot           # new limits
tsbox update --entry bot2.ts bot       # new entry file
tsbox update --spec box.json bot       # a whole new specification
```

`update` builds and checks the new version **while the old box keeps running** – a build error changes nothing.
Only then is the old box stopped and the new one started (if the old one ran). If the new one fails to start,
the old specification is started again. Name, storage and logs stay. The scripts are down only for stop plus
start (about 0.1–2 s), not for the build.

## Exit reasons

Every script exit has a reason, visible in `tsbox ps -a`, `inspect`, events and the `script_exited` event:
`exit`, `crash`, `heap`, `rss`, `threads`, `oom`, `watchdog`, `timeout`, `integrity`, `protocol`, `backpressure`,
`spawn_failed`, `killed`, `stopped`, `unhealthy`, `box_hung`, `box_died`, `box_shutdown`.
See [Exit codes and reasons](/reference/exit-codes).
