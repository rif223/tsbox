# Snapshot starts (Firecracker, opt-in)

```sh
tsbox daemon --snapshot-start firecracker      # or TSBOX_SNAPSHOT_START=firecracker; needs the jailer
```

Firecracker boxes can start from a snapshot of a prewarmed, empty microVM instead of booting a kernel. Measured
on one host (p50 of 20 starts; RAM: 8 idle boxes at the same time):

| Firecracker | cold boot | snapshot start |
|---|---|---|
| `tsbox run -d` (v8 / quickjs) | 1211 / 1191 ms | 495 / 501 ms |
| `tsbox run -q hello.ts` (v8 / quickjs) | 1631 / 1431 ms | 1029 / 829 ms |
| first HTTP request of a sleeping box (v8 / quickjs) | 1388 / 1270 ms | 725 / 541 ms |
| RAM per idle box, PSS (v8 / quickjs) | 81 / 64 MiB | 22 / 16 MiB |

The RAM drops because the guest memory of every restored box is a private mapping of the same snapshot file:
pages a box never writes are shared through the page cache.

gVisor boxes always start cold: a gVisor restore was hardly faster than a cold start (166 vs. 176 ms for v8,
162 vs. 166 ms for quickjs) and used 3–4 MiB more per box, so tsbox does not offer it.

## How it works

For every key the daemon makes, at the first start, a snapshot of a **prewarmed, empty box**. The key is:

- Firecracker, jailer and guest kernel (versions);
- the image (profile hash, rootfs);
- the runtime;
- the tsbox binary (SHA-256);
- the limits: memory, CPU, PIDs, oom_score_adj.

Making and using a snapshot:

- The guest agent of the template gets `ModeTemplate`. It reads the runtime into the page cache, reports ready
  and waits. No script ran, `/artifacts` is empty.
- The host pauses the VM and writes a full snapshot (`vm.snap`, `vm.mem`).
- Every further start with the same key loads both into a new, jailed VMM (`/snapshot/load`). Loading resets
  vsock, which wakes the agent. It reconnects and gets the header of the real box: artifacts, limits, 64 bytes
  of entropy and the wall-clock time.

If a restore fails, the box starts cold and the snapshot is dropped (`TSBOX_SNAPSHOT_REQUIRE=1` turns this
fallback off for tests). `tsbox inspect` shows `fromSnapshot: true`.

## Security

| Concern | Handling |
|---|---|
| Randomness (kernel, `/dev/urandom`, crypto) | Before anything else the agent mixes 64 bytes from the host in (`RNDADDENTROPY`) and forces `RNDRESEEDCRNG`. Without it every clone would continue with the CRNG state of the snapshot. |
| `Math.random` seed, crypto in JS | The runtime starts after the reseed; its seed is fresh. |
| ASLR | Script processes start after the reseed with a fresh layout. The kernel layout is the same in every clone, as without a snapshot: Firecracker boots `vmlinux` directly, without KASLR. The agent (PID 1) is the same in every clone. |
| Data of other boxes | The template never had a box, an artifact or a script. `vm.mem` is mapped `MAP_PRIVATE`; guest writes never reach the file. |
| UID separation | Unchanged: every script runs with its own UID. |
| Clock | The agent sets the wall clock from the header (`settimeofday`). |
| Files | Directory `snapshots/` 0700 root; files 0444 (the jailed VMM reads them through hard links in its chroot; the contents are not secret, nobody can write them). |
| Integrity | `snapshot.json` holds SHA-256 and size of every file. The hashes are verified at the first use after a daemon start, size, mtime, inode and missing write bits before every restore. Any difference or a foreign file makes the daemon build the snapshot again. |

Tested end to end per runtime: four boxes from one snapshot differ in `Math.random`, `crypto.getRandomValues`
and `randomUUID` and have the current time; a changed file (size), a flipped byte with the size and mtime kept
(found after a daemon restart) and a world-writable file are each refused and the snapshot is made again. The Go
attack tests (`TestEscape`, `TestLimits`, `TestThreads`, `TestSiblingsAndNetwork`) pass with
`TSBOX_SNAPSHOT_START=firecracker TSBOX_SNAPSHOT_REQUIRE=1`.

**Limits**
- A same-size change with the mtime reset by root is only found at the next daemon start. Whoever is root
  controls the daemon anyway.
- Snapshots need the jailer: the snapshot contains chroot-relative paths.
- VMGenID is not used; the agent reseeds.
- A snapshot takes about the guest RAM on disk (e.g. 192 MiB). At most 8 snapshots are kept, the most recently
  used.

Code: `snapshot.go`, `internal/driver/firecracker/snapshot_linux.go`, `internal/fcguest` (`template`, `warm`),
`internal/reseed`.
