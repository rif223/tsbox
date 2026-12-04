# Benchmarks

`bench_test.go` (`BenchmarkBox`, `BenchmarkBuild`): box with default limits (0.5 CPU), idle script, mean of 3 runs.

```bash
go test -run '^$' -bench . -benchtime 3x .                               # dev
TSBOX_TEST_DRIVER=gvisor go test -run '^$' -bench . -benchtime 3x .      # Linux, root
TSBOX_TEST_DRIVER=firecracker go test -run '^$' -bench . -benchtime 3x . # Linux, root, KVM
```

## Snapdragon X Elite laptop (ARM64)

| Metric | Windows 11, dev | WSL2, dev | WSL2, gVisor (systrap) |
|---|---|---|---|
| box until init ready | 62 ms | 6 ms | 1.44 s |
| 1 script until ready | 0.61 s | 45 ms | 2.2 s |
| 4 scripts until ready | 1.96 s | 53 ms | 3.1–6.1 s |
| stop, 1 / 4 scripts | 72 / 61 ms | 71 / 55 ms | 129 / 321 ms |
| RAM of the box, 1 / 4 scripts | 51 / 137 MiB | 41 / 71 MiB | 26 / 60 MiB |
| idle CPU, 1 / 4 scripts (‰ of a core) | 0 / 16 | 3 / 7 | 41 / 167 |
| build cold / from the cache | 3.1 s / 1.4 ms | 0.9 s / 0.3 ms | 15 s / 0.5 ms |

## AMD Ryzen 7 4800H, WSL2 (Firecracker nested under Windows)

| | firecracker | firecracker + `StartCPU 2` | gvisor (systrap) | gvisor + `StartCPU 2` | gvisor (kvm) |
|---|---|---|---|---|---|
| box until init ready | 1.06 s | 0.93 s | 1.19 s | 1.19 s | 1.24 s |
| 1 script until ready | 1.49 s | 1.07 s | 1.46 s | 1.33 s | 1.56 s |
| 4 scripts until ready | 1.84 s | 1.15 s | 2.38 s | 1.47 s | 2.83 s |
| RAM of the box (cgroup), 1 / 4 scripts | 45 / 78 MiB | 45 / 78 MiB | 26 / 61 MiB | 25 / 61 MiB | 28 / 62 MiB |
| idle CPU, 1 / 4 scripts (‰ of a core) | 12 / 22 | 11 / 21 | 15 / 50 | 15 / 44 | 9 / 25 |

## Interpretation

- **Build cache:** an unchanged script costs well under 1 ms instead of a build (15 s in the gVisor build sandbox).
- **Script start under gVisor needs CPU** (Deno start plus system calls via systrap). With 0.5 CPU, four scripts
  share half a core; the CFS quota loses 2–3× more than the pure CPU time. The **start boost** helps most.
- **Windows dev:** the time goes into process start, not into the CPU limit; the boost changes nothing there.
- **RAM:** under gVisor the sentry's shared memory is not counted in the box's `memory.current`. Firecracker's value
  is the guest's box cgroup; on the host every VM additionally needs its guest kernel and its own page cache of the
  Deno binary (about 60 MiB).
- **Idle CPU** under gVisor is about 4 % of a core per script (heartbeat, systrap stubs, sentry timers);
  Firecracker and dev are close to native.

## Where a build's time goes

Windows, dev, one changed small script: `deno info` (cache key) 0.2 s, `deno bundle --check` 1.9–2.5 s – of which
the type check is ≈ 1.65 s and bundling alone 0.2 s. Parallel builds of one box with three changed scripts:
`up -d` 6.9 s → 3.5 s.
