# Testing

```bash
go test ./...                                       # unit + E2E with the dev driver (all systems, needs Deno)
sudo bash scripts/wsl-test.sh                       # Linux/WSL as root: E2E with dev and gVisor
sudo TSBOX_DRIVERS=firecracker bash scripts/wsl-test.sh   # E2E with Firecracker (KVM)
TSBOX_FC_JAILER=1 TSBOX_TEST_DRIVER=firecracker go test -run 'TestFirecrackerJail' .   # as root
bash scripts/fuzz.sh                                # all fuzz targets
```

## What is covered

| Suite | What it does |
|---|---|
| **Attack suite** (`testdata/attack`) | scripts that try env, files, network, run, ffi, sys, `node:` modules, dynamic imports, workers, busy loops, heap and RSS bombs, thread bombs, raw stdout |
| **Escape simulation** (`__probe`, gVisor and Firecracker) | a native process with its own UID tries kill/ptrace/environ/mem of its siblings and init, `setuid(0)`, every write path, TCP, UDP and DNS – all must fail |
| **Canary in the box memory** | a secret that only the provider has is searched (ASCII, UTF-16LE, base64) in the memory of all box processes, incl. the sentry's memfd or the VM's memory, with a positive control |
| **Load test** | 8 boxes (4 with isolating drivers) × 2 scripts × 40 kv rounds next to a box under full load; every line must belong to the right box and script |
| **Fuzzing** | 21 targets: frames and payloads, manifest, grants and configuration, `tsbox.json`, log files, kv store, HTTP requests and host patterns, provider frames, `lock.json`, daemon state and API requests, cgroup files, `/proc` parsers, NDJSON, the Go provider router, CLI flags |
| **E2E** | lifecycle, states, logs, limits, SDKs, health checks, update, emit, quotas, gateway – with each driver |

One fuzz finding: `ParseBytes("Inf")`, `"NaN"` and values from 2⁶³ gave negative sizes; they are rejected now.

## CI

`.github/workflows/ci.yml` runs on Linux, Windows and macOS with the dev driver, plus fuzzing, a gVisor job
(systrap, plus kvm when the runner has `/dev/kvm`) and a Firecracker job (on runners with KVM). On failure the kvm
step prints `dmesg` and runsc's debug logs (`TSBOX_RUNSC_DEBUG`).

## Known gaps

- Firecracker ran nested under Windows and on GitHub runners; Linux on bare metal and aarch64 are missing.
- kvm, amd64 Linux and macOS are covered only by CI.
- The daemon and CLI paths of `update`, `emit` and `/v1/metrics` have no E2E test of their own yet.
