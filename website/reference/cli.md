# CLI reference

```
tsbox <command> [flags] [arguments]
tsbox help <command>       # = tsbox <command> -h
```

`-h` prints the help on stdout (exit 0). Errors print one line, the usage line and a hint; unknown flags and
commands get a suggestion. All output is ASCII.

| Command | Purpose |
|---|---|
| [`run`](#run) | start a script in a new box |
| [`ps`](#ps) | list boxes |
| [`logs`](#logs) | logs of a box |
| [`stats`](#stats) | live resource usage |
| [`stop` / `start` / `restart` / `rm`](#stop-start-restart-rm) | lifecycle |
| [`inspect`](#inspect) | specification and status as JSON |
| [`update`](#update) | rebuild or change a box, then swap |
| [`emit`](#emit) | message to the scripts |
| [`health`](#health) | run health checks now |
| [`events`](#events) | follow events |
| [`up` / `down`](#up-down) | projects from `tsbox.json` |
| [`daemon`](#daemon) | run, start or stop tsboxd |
| [`doctor`](#doctor) | check the environment |
| [`setup`](#setup) | install tsboxd permanently |
| [`check`](#check) | type-check and build without starting |
| [`types`](#types) | editor types |
| [`sdk`](#sdk) | manage and develop SDKs |
| `version` | show the version (and SDK API version) |

`check`, `types` and `sdk` work locally; all other box commands talk to tsboxd.

## run

```
tsbox run <script.ts> [flags]
```

Starts a script in a new box. In the foreground it streams logs and events, removes the box at the end and exits
with the script's code; with `-d` it prints the box name and returns.

**Box**

| Flag | Default | Meaning |
|---|---|---|
| `--driver` | **required** | `gvisor` \| `firecracker` \| `dev` |
| `--name` | file name + random suffix | name of the box (`[a-z0-9-]{1,48}`) |
| `--mem` | `128Mi` | RAM of the box, at least `32Mi` |
| `--cpu` | `0.5` | CPU cores (0.1 – 64) |
| `--pids` | `64` | processes and threads (8 – 4096) |
| `--start-cpu` | `0` | CPU cores at start until all scripts are ready (≤ 30 s; 0 = no boost) |
| `--restart` | `no` | `no` \| `on-failure[:max]` \| `always` |
| `--profile` | `default` | rootfs profile (gVisor/Firecracker) |
| `--storage` | file name | storage area for kv |
| `--label` | | `key=value`, repeatable (keys `tsbox.*` reserved) |
| `--expose` | `false` | reachable through the gateway at `/<box>/` |
| `-d` | `false` | start in the background |
| `--rm` | `false` | with `-d`: remove the box after it ends |
| `-q` | `false` | no status messages (the "NO isolation" warning stays) |

**Script**

| Flag | Default | Meaning |
|---|---|---|
| `--heap` | `64Mi` | V8 heap |
| `--rss` | `0` | private memory (0 = only the box limit) |
| `--threads` | `32` | threads |
| `--timeout` | `0` | run time limit (0 = unlimited) |
| `--watchdog` | `10s` | end a blocked event loop after (0 = off) |
| `--params` | | JSON parameters (not secret) |
| `--params-file` | | file with the JSON parameters |

**Health check** (any of them turns the check on)

| Flag | Default |
|---|---|
| `--health-interval` | `30s` |
| `--health-timeout` | `5s` |
| `--health-retries` | `3` |
| `--health-start-period` | `0` |
| `--on-unhealthy` | `none` \| `restart` |

**SDKs** (also for `check` and `sdk test`)

| Flag | Meaning |
|---|---|
| `--sdk <name\|path>` | activate an SDK (repeatable) |
| `--grant <sdk>:<right>=<value>` | grant a right (repeatable) |
| `--sdk-config <sdk>:<name>=<value>` | setting; secrets as `file:<path>` or `env:<NAME>` |

```bash
tsbox run bot.ts --driver gvisor --mem 256Mi --cpu 1 --rss 96Mi --timeout 30s
tsbox run -d --name bot --restart always --driver gvisor bot.ts
tsbox run fetch.ts --driver gvisor --sdk http --grant http:host=api.github.com
```

## ps

```
tsbox ps [-a] [--json]
```

| Flag | Meaning |
|---|---|
| `-a` | also ended boxes |
| `--json` | as JSON |

Columns: `BOX STATE SCRIPTS DRIVER UPTIME ROUTE PROJECT`.

## logs

```
tsbox logs [-f] [--since 10m|<RFC3339>] [--script <name>] [-n <lines>] [-t] <box>
```

| Flag | Meaning |
|---|---|
| `-f` | follow new lines until the box ends |
| `--since` | from a point in time (RFC 3339) or a duration (`10m`) |
| `--script` | only this script |
| `-n` | only the last n lines |
| `-t` | print timestamps |

## stats

```
tsbox stats [--json] [--no-stream] [<box>]
```

| Flag | Meaning |
|---|---|
| `--no-stream` | print only once |
| `--json` | as JSON (with stream: one line per second) |

Columns: `BOX SCRIPT STATE RAM/LIMIT CPU PIDS RESTARTS UPTIME`.

## stop, start, restart, rm

```
tsbox stop [-t 5s] <box>…
tsbox start <box>…
tsbox restart [-t 5s] <box>…
tsbox rm [-f] [--data] <box>…
```

| Flag | Meaning |
|---|---|
| `-t` | deadline for the scripts, e.g. `10s` or `10` (seconds); default `5s` |
| `-f` (rm) | also running boxes (stop them first) |
| `--data` (rm) | also delete the kv data of their storage areas; kept (exit code `1`) if another box uses an area |

`start` passes `env:` secrets from the current environment again.

## inspect

```
tsbox inspect <box>…
```

Specification and status as JSON, without secret values.

## update

```
tsbox update [--spec box.json | --mem --cpu --pids --entry --params --script] [-t 5s] <box>
```

| Flag | Meaning |
|---|---|
| `--spec` | replace the whole specification with this JSON file (`BoxSpec`, as in `inspect` `.spec`) |
| `--mem`, `--cpu`, `--pids` | new box limits |
| `--entry` | new entry file of the script |
| `--params` | new parameters of the script (JSON) |
| `--script` | script for `--entry` and `--params` (default: the only script) |
| `-t` | deadline for the old scripts (default `5s`) |

Without flags it rebuilds the box from its changed files.

## emit

```
tsbox emit [--script <name>] <box> <topic> [<json>]
tsbox emit --event <sdk>:<event> [--script <name>] <box> [<json>]
```

Sends an `@tsbox/inbox` message (or, with `--event`, a raw event of any active SDK) to the scripts that
subscribed. Prints how many received it.

## health

```
tsbox health [--script <name>] [--json] <box>
```

Runs the health checks now. Exit code `0` only if all passed.

## events

```
tsbox events [--since 1h|<RFC3339>] [--box <name>] [--json]
```

Follows events; `--since` also shows earlier ones (ring buffer of 1000).

## up, down

```
tsbox up [-d] [-f tsbox.json]
tsbox down [-f tsbox.json]
```

| Flag | Meaning |
|---|---|
| `-d` | in the background (otherwise follow the logs; Ctrl+C stops the boxes) |
| `-f` | project file (default `tsbox.json`) |

## daemon

```
tsbox daemon [flags]       # tsboxd in the foreground
tsbox daemon start         # user daemon in the background, without idle exit
tsbox daemon stop [-f]     # end the user daemon (-f: also with running boxes)
```

| Flag | Default | Meaning |
|---|---|---|
| `--system` | | system daemon (Linux, root): socket `/run/tsbox/tsboxd.sock` for the group `--group` |
| `--group` | `tsbox` | group with access to the system socket |
| `--socket` | | path of the socket |
| `--idle` | `0` | exit after this much idle time (0 = never) |
| `--gateway` | `TSBOX_GATEWAY` | address for incoming HTTP, e.g. `0.0.0.0:8080` (off without it) |
| `--metrics-addr` | `TSBOX_METRICS_ADDR` | also serve `GET /metrics` on this TCP address |
| `--tenant-label` | `TSBOX_TENANT_LABEL` | label that groups boxes into tenants |
| `--tenant-quota` | `TSBOX_TENANT_QUOTA` | quota per tenant, e.g. `boxes=10,memory=2Gi,cpu=4,pids=1024` |
| `--rootfs` | `TSBOX_ROOTFS` | rootfs of profile `default` |
| `--profiles` | `TSBOX_PROFILES` or `/var/lib/tsbox/profiles` | directory of named profiles |
| `--platform` | `TSBOX_PLATFORM` | gVisor platform: `systrap` \| `kvm` |
| `--fc-kernel` | `TSBOX_FC_KERNEL` | guest kernel of the firecracker driver |
| `--fc-jailer` | `TSBOX_FC_JAILER`, else `jailer` from `PATH` if present | the jailer every VMM runs under (path, `1` = from `PATH`, `0` = without jailer) |
| `--allow-dev-driver` | off | system daemon: allow the dev driver (its boxes run as root without isolation) |
| `--oom-score-adj` | `500` | `oom_score_adj` of box processes (Linux; 0 = unchanged) |

## doctor

```
tsbox doctor
```

Checks `runsc`, cgroup v2, rootfs and profiles, Deno, KVM, Firecracker, the daemon, the usable drivers, and on
Windows the redirection of packaged apps.

## setup

```
tsbox setup [--dry-run] [--no-rootfs] [--no-systemd] [--firecracker] [--force]
tsbox setup --remove
```

| Flag | Meaning |
|---|---|
| `--dry-run` | only show what would happen |
| `--no-rootfs` | do not build the rootfs |
| `--no-systemd` | no systemd unit |
| `--firecracker` | also install the firecracker binary, jailer and guest kernel |
| `--force` | replace an existing systemd unit that differs |
| `--remove` | stop tsboxd and remove what starts it; boxes, rootfs and group stay |

## check

```
tsbox check <script.ts> [--sdk …] [--grant …] [--sdk-config …]
```

Builds with type checking and SDK checks, without starting. Prints `ok  <file>  sha256:<hash>`; exit code `1` if
the build fails.

## types

```
tsbox types [--dir .] [--sdk …]
```

Writes `.tsbox/types/` and the imports in `deno.json` for the editor.

## sdk

```
tsbox sdk ls
tsbox sdk info <name|path>
tsbox sdk add <path|git+https://…#ref>
tsbox sdk rm <name>
tsbox sdk init <name> [--provider deno|go] [--dir .]
tsbox sdk test <dir> [--grant …] [--sdk-config …]
```

See [Writing your own SDK](/sdks/writing-an-sdk) and [Installing and sharing](/sdks/installing).

## Exit codes

See [Exit codes and reasons](./exit-codes).
