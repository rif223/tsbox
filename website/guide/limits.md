# Limits

Every box and every script has hard limits. A script that exceeds one is ended with a clear
[reason](/reference/exit-codes#exit-reasons); `tsbox run` exits with code `137`.

## Box limits

| Flag | `tsbox.json` | Default | Range | Meaning |
|---|---|---|---|---|
| `--mem` | `limits.memory` | `128Mi` ¹ | ≥ `32Mi` | RAM of the whole box, without swap |
| `--cpu` | `limits.cpu` | `0.5` | 0.1 – 64 | CPU cores |
| `--pids` | `limits.pids` | `64` ¹ | 8 – 4096 | processes + threads (Windows: processes) |
| `--start-cpu` | `limits.startCpu` | `0` (off) | `cpu` – 64 | CPU boost at start, see below |

¹ With the Go API and `tsbox.json`, a zero value scales with the number of scripts `n`:
memory `max(128Mi, 48Mi + 64Mi·n)`, PIDs `max(64, 32 + 24·n)`.

When the box runs out of memory, the kernel's OOM killer ends the **largest script** (reason `oom`) – not the
whole box. Under gVisor with the kvm platform and under the dev driver the whole box may end instead.

## Script limits

| Flag | `tsbox.json` | Default | Meaning | Reason |
|---|---|---|---|---|
| `--heap` | `limits.heap` | `64Mi` (min `16Mi`) | V8 heap | `heap` |
| `--rss` | `limits.rss` | `0` = only the box limit | private memory of the script | `rss` |
| `--threads` | `limits.threads` | `32` (min 12) | threads of the Deno process | `threads` |
| `--timeout` | `limits.timeout` | `0` = unlimited | run time | `timeout` |
| `--watchdog` | `limits.watchdog` | `10s` (`0` = off) | blocked event loop | `watchdog` |

### Heap vs. RSS

- **Heap** is V8's JavaScript heap. Deno ends the script itself when it is exhausted.
- **RSS** is the private memory of the process, including native memory (buffers, WebAssembly). It is measured:
  under gVisor as `VmRSS − baseline` (approximate; an idle script reports 0), under Firecracker and dev/Linux
  as `RssAnon` (exact), on Windows as private memory.

### Watchdog

`@tsbox/core` sends a heartbeat from the script's event loop. If it stops for longer than `--watchdog`
(e.g. `while (true) {}`), the script is ended with reason `watchdog`. A script that is alive but no longer does
its work is a case for [health checks](./health-checks).

### Threads

Enforced as `RLIMIT_NPROC` per UID under gVisor and Firecracker (hard), measured on dev/Linux, not enforced on
Windows. Deno itself needs about 7 threads.

## CPU boost at start

Starting Deno costs CPU – under gVisor with 0.5 cores, starting four scripts can take several seconds. The opt-in
**start boost** gives the box more CPU until all scripts are `ready` or have ended, for at most 30 seconds:

```bash
tsbox run bot.ts --driver gvisor --cpu 0.5 --start-cpu 2
```

It works under gVisor and Firecracker (cgroup `cpu.max`) and dev on Windows (job object). If the limit cannot be
reset afterwards, the box is ended. Restarts of single scripts trigger no boost.

## Limits of SDK calls

Every SDK method has its own limits from the [manifest](/sdks/manifest#methods): rate and burst per script,
concurrency, parameter size, result size and time limit. Independent of that, a script may have at most
**16 concurrent SDK calls**, and every frame is at most **1 MiB**.

## Log rate

Each script may log **20 lines/s** with a burst of 100; more lines are dropped and counted
(`ScriptStatus.DroppedLogLines`, metric `tsbox_script_log_lines_dropped_total`).

## Host protection

All host processes of a box get `oom_score_adj` **500** (tsboxd itself runs with −500), so if the host runs out of
memory, boxes are hit before anything else. Change it with `tsbox daemon --oom-score-adj`.

## What is enforced where

| Limit | gvisor | firecracker | dev (Windows) | dev (Linux/macOS) |
|---|---|---|---|---|
| Box RAM | cgroup, hard; the kernel ends the largest script | cgroup in the guest, hard | job object + watchdog (whole box) | watchdog (Linux), macOS: no |
| Box CPU / PIDs | cgroup | host cgroup of the VM / cgroup in the guest | job object (processes instead of threads) | no |
| Script RSS | `VmRSS − baseline` (measured) | `RssAnon` (exact) | private memory | `RssAnon` (Linux), macOS: no |
| Script threads | `RLIMIT_NPROC` per UID (hard) | `RLIMIT_NPROC` per UID (hard) | no | measured (Linux) |
| Heap, run time, watchdog, integrity, protocol | ✅ | ✅ | ✅ | ✅ |

## Changing limits of a running box

```bash
tsbox update --mem 256Mi --cpu 1 bot
```

The new specification is built and checked while the old box keeps running; then the old box is replaced. See
[Managing boxes](./managing-boxes#updating-a-box).
