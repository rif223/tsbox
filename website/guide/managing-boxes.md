# Managing boxes

All box commands talk to the daemon **tsboxd**. If you ran `tsbox setup`, it is always running; otherwise the
CLI starts it on demand. See [Running tsboxd](/operations/daemon).

::: tip Web UI
Everything on this page is also available in the browser with [Boxhand](/ecosystem/boxhand).
:::

## Overview

```bash
tsbox run -d --name bot --restart always --driver gvisor bot.ts   # create and start in the background
tsbox ps -a                                          # list boxes (also ended ones)
tsbox logs -f --since 10m bot                        # follow logs
tsbox stats                                          # live table: RAM/LIMIT, CPU, PIDS, RESTARTS, UPTIME
tsbox stop bot · tsbox start bot · tsbox restart bot · tsbox rm -f bot
tsbox inspect bot                                    # JSON without secret values
tsbox update bot                                     # rebuild from changed files, then swap
tsbox emit bot reload '{"force":true}'               # message to the scripts (@tsbox/inbox)
tsbox health bot                                     # run the health checks now
tsbox events --since 1h                              # what happened
```

## Starting in the background

```bash
tsbox run -d --name bot --driver gvisor --restart on-failure bot.ts
```

`-d` prints the box name and returns. Add `--rm` to remove the box after it ends. Labels help to group boxes:

```bash
tsbox run -d --name bot-a --label team=a --label env=prod --driver gvisor bot.ts
```

(Label keys starting with `tsbox.` are reserved.)

## Listing: `ps`

```bash
tsbox ps          # running boxes
tsbox ps -a       # also ended ones
tsbox ps --json
```

```
BOX     STATE                SCRIPTS  DRIVER  UPTIME  ROUTE   PROJECT
bot     running (unhealthy)  1/1      gvisor  3h12m   /bot/   -
job     exited (timeout)     0/1      gvisor  -       -       -
```

The state shows the worst health of a running box, and for an ended single-script box its exit code or reason –
like `docker ps`. `ROUTE` is the path of an [exposed](./http-gateway) box on the gateway, `PROJECT` the
[project](./projects) it belongs to.

## Logs

```bash
tsbox logs bot                       # everything stored
tsbox logs -f bot                    # follow until the box ends
tsbox logs --since 10m bot           # duration …
tsbox logs --since 2026-12-01T08:00:00Z bot   # … or RFC 3339
tsbox logs --script cron -n 50 -t bot         # one script, last 50 lines, with timestamps
```

Logs are stored per script in `<state>/boxes/<box>/logs/<script>.log` as JSON lines, rotated at 10 MiB with one
older file kept (2 × 10 MiB). Each script may log 20 lines/s (burst 100).

## Resource usage: `stats`

```bash
tsbox stats                 # live table for all boxes
tsbox stats bot --no-stream # print once
tsbox stats --json          # one JSON line per second
```

```
BOX  SCRIPT  STATE    RAM/LIMIT        CPU   PIDS  RESTARTS  UPTIME
bot  *       running  41MiB / 128MiB   1.2%  12    0         3h12m
bot  main    running  18MiB / 96MiB    1.1%  9     0         3h12m
```

The `*` row is the whole box; one row per script follows (RAM/LIMIT there is the script's RSS and its `--rss`
limit, `-` where it cannot be measured).

## Inspecting

```bash
tsbox inspect bot
```

prints the specification and status as JSON – limits, SDKs, grants, labels, driver, profile fingerprint, script
states, health and last exit. Secrets appear only as their references (`env:NAME`, `file:path`).

## Stopping, starting, removing

```bash
tsbox stop -t 10s bot     # grace period for the scripts (default 5s)
tsbox start bot           # rebuilds changed sources; passes env: secrets again
tsbox restart bot
tsbox rm bot              # only stopped boxes
tsbox rm -f bot           # also running ones
tsbox rm --data bot       # with its kv data
```

All of them accept several box names. kv data survives `rm` without `--data` – it belongs to the storage area.

## Updating a box

```bash
tsbox update bot                                  # rebuild from the changed files
tsbox update --mem 256Mi --cpu 1 --pids 128 bot   # new box limits
tsbox update --entry bot2.ts --params '{"v":2}' bot
tsbox update --script cron --entry cron2.ts bot   # in a box with several scripts
tsbox update --spec box.json bot                  # whole specification (as in `tsbox inspect` .spec)
tsbox update -t 10s bot                           # grace period for the old scripts
```

The new version is built and checked while the old one keeps running – a build error changes nothing. Then the
old box is stopped and the new one started (if the old one was running). If the new one does not start, the old
specification is started again. Name, storage and logs stay.

## Events

```bash
tsbox events                 # follow
tsbox events --since 1h      # also earlier ones (ring buffer of 1000)
tsbox events --box bot --json
```

See [Events](/reference/events) for all kinds.

## Exit codes of the CLI

`tsbox run` passes on the script's exit code (or `137`, `126`, `125`, `130`); all other commands exit with `0` on
success, `1` on failure and `2` on wrong input. See [Exit codes](/reference/exit-codes).
