# Threat model and invariants

## Trust zones

```
T0   host: tsboxd (engine), built-in providers, secrets, state              trusted
T0c  CLI / API clients with access to the socket or pipe                     like the docker group (= rights of tsboxd)
T0'  external providers (host processes, installed by the operator)         trusted by the operator
═════ stdin/stdout of "runsc run" (frames) ═════════════════════════════════════════════════
T1   box (gVisor, --network=none, --host-uds=none, --overlay2=none, ro rootfs):
     tsbox-init as UID 0 of the sandbox, capabilities only SETUID/SETGID/KILL   considered compromisable
═════ pipes per script ═════════════════════════════════════════════════════════════════════
T2   script: Deno, own UID, no capabilities, no_new_privs, RLIMIT_NPROC, empty environment,
     --allow-read=<own artifact>, --no-remote --no-npm --no-config --no-lock    untrusted
TB   build sandbox (gVisor, no network, UID 65534, sources ro, output via stdout)  untrusted
```

tsbox assumes that **the script is hostile** and that **tsbox-init inside the box may be compromised**. The host
therefore trusts nothing that comes out of a box except what it can verify from the channel itself.

## Invariants

| # | Invariant | Enforcement | Evidence |
|---|---|---|---|
| I1 | Identity only from the channel | box = the driver's pipe, script = init's pipe; the `sid` in the frame is overwritten | E2E `TestIdentityAndStop`, fuzz |
| I2 | No secret in the box | config stays on the host, `start` frame without secrets, init environment empty; tsboxd stores only references, `env:` values in memory only | `TestSecretsNotPersisted`, `TestCanaryInBoxMemory` (memory of all box processes incl. the sentry's memfd, with positive control) |
| I3 | Box without network and without ports | `runsc --network=none`; Deno without `--allow-net`; the gateway hands requests in as frames | `TestSiblingsAndNetwork` (TCP, UDP, DNS with a native process) |
| I4 | Script only with its own artifact; no env/write/run/ffi/sys/net | Deno flags, empty environment, own UID | `TestEscape` (incl. `node:`, dynamic imports, workers) |
| I5 | Bytes from the box do not crash the host | strict codec, `recover` for providers; sizes without NaN/Inf | 21 fuzz targets for all parsers |
| I6 | DoS stays in the box or script | cgroup (no swap, cpu, pids), the kernel OOM hits the largest script, box watchdog with `cgroup.kill`; per script heap, RSS, threads, run time, watchdog; every queue bounded; host OOM hits boxes first | `TestLimits`, `TestThreads`, `TestBoxOOM`, `TestOOMScoreAdj`, `TestLoadManyBoxes` |
| I7 | SDK calls only within the grants | core + provider, default: deny | `TestSDK*`, provider unit tests |
| I8 | No writable path in the box | ro rootfs without overlay, `/tmp` empty and ro, no rw mounts | `TestProfile`, `TestSiblingsAndNetwork` |
| I9 | Only checked artifacts run | content-addressed, init checks SHA-256 before every start | `TestIntegrity` |
| I10 | Build without network and without host write access | build sandbox (gVisor) or `--no-remote --no-npm` (dev) | `TestBuildSandbox`, build unit tests |
| I11 | Scripts of one box cannot reach each other | own UID, no ptrace/kill; `cmdline`/`status` stay readable (gVisor ignores `hidepid`) | `TestSiblingsAndNetwork` |
| I12 | Only authorized users control tsboxd | socket 0600 (user) or 0660 `root:tsbox` (system), directories 0700/0750 with owner check; Windows: named pipe with a DACL for the user only, the client checks the owner of the pipe server | `TestAutostartIdleAndPerms` |

## How it is tested

- **Attack suite** (`testdata/attack`): env, files, network, run, ffi, sys, `node:` modules, dynamic imports,
  workers. Under gVisor and Firecracker additionally an **escape simulation**: a native process with its own UID
  tries kill/ptrace/environ/mem of its siblings, init, `setuid(0)`, every write path and TCP, UDP and DNS – and
  must fail at all of them.
- **Canary in the box memory:** a secret that only the provider on the host has is searched as ASCII, UTF-16LE
  and base64 in the memory of all host processes of the box (under gVisor including the sentry's memfd, under
  Firecracker the VM's memory); a marker passed on purpose must be found (positive control).
- **Fuzzing:** 21 targets – frames, manifest, grants, `tsbox.json`, log files, kv store, HTTP requests and host
  patterns, provider frames, `lock.json`, daemon state and API requests, cgroup files, `/proc` parsers, NDJSON,
  the Go provider router, CLI flags. They run in CI.
- **Load test:** many boxes × scripts × kv rounds next to a box under full load; every line must belong to the
  right box and script.

See [Testing](/internals/testing).
