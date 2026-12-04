# Exit codes and reasons

## `tsbox run`

| Exit code | Meaning |
|---|---|
| the script's code | regular end (`Deno.exit(n)`; an unhandled error ⇒ 1) |
| `137` | a limit was exceeded: `rss`, `threads`, `heap`, `oom`, `watchdog`, `timeout`; or `unhealthy` (`--on-unhealthy restart`) |
| `126` | `integrity` (the artifact changed) or `protocol` (invalid bytes on stdout) |
| `125` | an error of tsbox or tsboxd (build, start) |
| `2` | wrong input: unknown command or flag, invalid value, missing script |
| `130` | Ctrl+C |

## All other commands

| Exit code | Meaning |
|---|---|
| `0` | success |
| `1` | failure: box not found, build failed in `check`, tsboxd not reachable, a health check failed, … |
| `2` | wrong input |
| `130` | Ctrl+C in `logs -f`, `stats`, `events` and `up` |

## Exit reasons

Every end of a script has a reason – in `tsbox ps`, `inspect`, the event `script_exited` and `ScriptStatus.LastExit`.

| Reason | Meaning | Counts as failure | Restarts |
|---|---|---|---|
| `exit` | exit code 0 | no | only with `always` |
| `crash` | exit code ≠ 0 or an unhandled error | yes | `on-failure`, `always` |
| `heap` | V8 heap limit | yes | ✅ |
| `rss` | script RSS limit | yes | ✅ |
| `threads` | thread limit | yes | ✅ |
| `oom` | the box ran out of memory; the kernel ended the script | yes | ✅ |
| `watchdog` | the event loop was blocked too long | yes | ✅ |
| `timeout` | run time limit | yes | ✅ |
| `unhealthy` | health check failed with `onUnhealthy: restart` | yes | ✅ |
| `backpressure` | the script did not read its frames fast enough | yes | ✅ |
| `spawn_failed` | the process could not be started | yes | ✅ |
| `killed` | killed by a signal | yes | ✅ |
| `integrity` | the artifact's hash did not match | yes | **never** |
| `protocol` | invalid bytes on the frame channel | yes | **never** |
| `stopped` | stopped by the operator | no | no |
| `box_shutdown` | the box was shut down | no | no |
| `box_hung` | the box stopped answering pings | yes | quarantined |
| `box_died` | the sandbox ended unexpectedly | yes | quarantined |

## Script and box states

**Script:** `pending` → `starting` → `running` → `ready` (opt-in) → `exited`; also `backoff` (waiting to restart)
and `broken` (circuit breaker open, or `integrity`/`protocol`).

**Box:** `created`, `starting`, `running`, `stopping`, `exited`, `failed`, `quarantined` (hung or died; no automatic
restart).

**Health:** `starting`, `healthy`, `unhealthy`, `none` (configured, but no handler).
