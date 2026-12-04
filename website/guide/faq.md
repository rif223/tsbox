# FAQ

### Is tsbox a replacement for Docker?

No. Docker runs whole applications with their own filesystems and networks. tsbox runs **TypeScript scripts**
with no network and no filesystem, and gives them capabilities through SDKs. It borrows Docker's workflow (`run`,
`ps`, `logs`, a daemon, a project file) because it is familiar.

### Can I use npm packages?

Not at run time – builds use `--no-remote --no-npm`, and boxes have no network. Vendor the code you need next to
the script (as plain TypeScript/JavaScript files); it is bundled into the artifact.

### Can a script use `fetch`?

Not the global one – there is no network in the box. Use [`@tsbox/http`](/sdks/http) with a granted host. Its
`fetch` returns a simplified response (`status`, `headers`, `body` as text, `json()`).

### Can a script read files?

Only what was bundled into it at build time (relative imports, JSON imports). Persistent data goes into
[`@tsbox/kv`](/sdks/kv). For anything else, write an [SDK](/sdks/writing-an-sdk).

### Can a script receive HTTP requests?

Yes – through the [gateway](./http-gateway), without a port in the box.

### Why must I always pass `--driver`?

So that a box never silently runs without isolation. If you forget it on a machine with gVisor, you get an error
instead of an unprotected `dev` box.

### Is the `dev` driver safe for untrusted code?

**No.** It only uses Deno's permissions. Set `TSBOX_REQUIRE_ISOLATION=1` on machines that run untrusted code.

### Which Deno version runs my script?

With `dev`, the host's Deno (2.9). With `gvisor` and `firecracker`, the Deno in the rootfs **profile** of the box.
Build a [profile](/operations/profiles) for another version and select it with `--profile`.

### How fast is it?

A box with one script is ready in about 45 ms (dev on Linux) to 1.5–2.2 s (gVisor, Firecracker). Unchanged
scripts come from the build cache in under a millisecond. See [Benchmarks](/internals/benchmarks).

### How much memory does a box need?

Measured: about 25–45 MiB for a box with one idle script, 60–80 MiB with four, depending on the driver. The default
limit is 128 MiB.

### Can scripts in one box talk to each other?

Not directly. They share nothing but the box's limits. Use kv with a shared storage area across boxes, or route
messages through the host with `inbox`.

### Where is my data?

In the state directory – see [State and files](/operations/state). kv data is under `<state>/kv/<storage>/`.

### Can I run tsbox in Kubernetes?

tsbox needs gVisor/Firecracker and cgroup v2 access, which usually means a privileged pod or a dedicated node.
It is not a tested setup yet.

### Is it production-ready?

tsbox is pre-1.0 and has not had an independent security audit. Read [Known limits](/security/limits) before
running hostile code.
