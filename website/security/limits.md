# Known limits

Read this before running hostile code with tsbox.

1. **A bug in gVisor or in KVM/Firecracker can break the boundary.** Keep `runsc`, `firecracker` and the host
   kernel up to date. For really hostile code, run tsbox in a VM of its own without secrets or access to your
   network; in WSL2, a distribution without `/mnt/c` and without Windows interop.

2. **Membership in the group `tsbox` is equivalent to the daemon's user** – like the `docker` group. Whoever
   controls tsboxd can, for example, start SDKs with external providers, which run on the host as the daemon's
   user, and name `file:` secrets it reads with that user's rights. The system daemon of `tsbox setup` runs as
   the user `tsbox`; scripts reach it as uploads, never as paths. Under a system daemon that runs as root the
   group is equivalent to root.

3. **External SDK providers are host code** – like Docker plugins. Install only SDKs whose code you trust.

4. **Scripts in the same box are one trust domain.** Under gVisor they can read each other's `cmdline` and
   `status`. A compromised init can impersonate scripts of the same box. Put code that must not see each other
   into separate boxes.

5. **The build reads the files a script imports.** A JSON or code import is inlined into the artifact, and the
   script can send it out through an SDK it was granted. With `gvisor` and `firecracker` the build sees only the
   script's directory (plus `@tsbox/core` and the activated SDKs), so put a foreign script into a directory of its
   own, without secrets next to it. With `dev` the build may import any local file.

6. **Exposed boxes handle requests of whoever reaches the gateway.** The box still has no network and no port, and
   `serve` bounds every request, but the script now handles input from that network. Bind the gateway to
   `127.0.0.1` behind a reverse proxy, never put it on the origin of the API or a web UI, and set a `token` for
   boxes that are not public. All exposed boxes share one origin: cookies are dropped and responses sandboxed – do
   not build logins on that origin.

7. **Side channels** (timing, Spectre) between boxes on the same host are not addressed.

8. **No independent audit** has been done yet.

## Smaller residual risks

- The **dev driver does not isolate** at all.
- **Runtime choice:** a box picks its runtime among those the operator allows, so the weakest allowed one
  counts. `deno` (opt-in) has the largest surface; `quickjs` the smallest.
- **Hash flooding in `quickjs`:** which property names and `Map` keys collide in QuickJS does not depend on a secret, so a script
  that puts untrusted strings into objects or maps can be slowed down by crafted keys. This costs only the box's
  own CPU (limited by `--cpu`); use `v8` for scripts that index untrusted input. `v8` boxes get a random seed
  per box.
- **Type check of `v8`/`quickjs` boxes:** tsc runs in the build sandbox like the bundler. It checks types, not
  feature availability: `Intl` and `Temporal` pass the check in `quickjs` and fail at run time (with a hint).
- **Snapshot starts** (opt-in, Firecracker only): every restored box of one snapshot shares the address-space
  layout and the Go runtime seeds of the guest agent; scripts start after the restore with fresh layouts and run
  under other UIDs. Snapshots need the jailer.
- **WebSockets** count as running requests: a box with open connections is not stopped when idle; bound it
  with `maxConns` and `--ws-tenant-conns`.
- With **`StartCPU`** (opt-in) a box may use up to 30 s more CPU than `CPU` at every start. Restarts of single
  scripts trigger no boost, and only the operator starts a box.
- The **per-script RSS limit is approximate under gVisor** (`VmRSS − baseline`). The baseline (VmRSS of an empty
  runtime) is measured once per rootfs and init binary; an idle script reports 0 RSS. The box memory limit is exact.
- **Installed SDKs live in the daemon's state**; a user's `tsbox sdk add` does not affect the system daemon.
- **Tenant quotas** sum the box limits, not measured use.
