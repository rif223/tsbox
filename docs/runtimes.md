# JavaScript runtimes

tsbox runs scripts with one of three JavaScript runtimes. A box names its runtime like its driver; the
operator decides which runtimes boxes may use.

| Runtime | What it is | Use it for |
|---|---|---|
| `v8` (default) | V8 15.8 without JIT (`--jitless`), with the V8 sandbox, in a small Rust host (`runtimes/v8`) | everything; full web platform of tsbox (Intl, Temporal, compression streams) |
| `quickjs` | QuickJS-ng 0.18 compiled to WebAssembly, run by wasmtime (`runtimes/quickjs`) | the smallest attack surface and memory per box; slower for pure computation |
| `deno` | the image's Deno 2.9 with tsbox's command line (as before) | existing scripts that need Deno; opt-in only |

```sh
tsbox daemon --allow-runtime v8,quickjs --default-runtime v8   # operator
tsbox run --driver gvisor --runtime quickjs app.ts             # box with quickjs
tsbox run --driver gvisor app.ts                               # box with the default (v8)
tsbox up --runtime quickjs                                     # boxes of tsbox.json without "runtime"
```

`tsbox.json`: `"boxes": {"api": {"driver": "gvisor", "runtime": "quickjs", ...}}`.

- Without `--allow-runtime` boxes cannot choose: every box gets the image's default runtime (`v8` in an
  image built by this release, `deno` in an image of earlier releases) and `--runtime` is refused
  ("this daemon offers no runtime choice").
- **Deno only on request:** a box gets the runtime `deno` only if the operator names it,
  `tsbox daemon --allow-runtime v8,quickjs,deno`, and the image contains Deno (`scripts/build-rootfs.sh` with
  `DENO=…`, `tsbox setup --deno`).
- A runtime the daemon does not allow is refused before the build:
  `runtime "x" is not allowed for this daemon (allowed: quickjs, v8; tsbox daemon --allow-runtime)`.
- A runtime the image does not contain is refused too (`not installed in this image (installed: ...)`).
- Per tenant (label of `--tenant-label`): `--tenant-runtime a=quickjs --tenant-runtime '*=quickjs+v8'`
  (`*` = tenants without an own rule and boxes without the label). A tenant's default is the daemon's default
  if the tenant may use it, else the first runtime of its rule.
- `tsbox doctor` lists the runtimes (allowed, default, missing features); `tsbox ps` has a RUNTIME column,
  `tsbox inspect` shows `"runtime"`.
- `--heap` applies to every runtime.

## Building scripts without Deno

Scripts of `v8` and `quickjs` boxes are bundled with **esbuild**, linked into tsbox as a Go library; tsboxd
needs no Deno on the host for them. Under gVisor and Firecracker the bundler runs in the same build sandbox as
before (no network, UID 65534, sources read-only), as `tsbox __bundle`.

- Imports: files of the script's directory (relative paths, `file:` URLs), JSON
  (`import cfg from "./config.json" with { type: "json" }`), `@tsbox/core` and the active SDKs.
- Dynamic `import()` with a fixed path, or with a pattern such as `` import(`./plugins/${name}.ts`) ``, is
  resolved at build time: the matching files end up in the bundle. An import whose path is only known at run
  time fails at run time (the runtimes load no modules).
- Refused at build time: npm, jsr, node and remote imports, bare package names that are not SDKs, files
  outside the build context (symbolic links included).
- **Type check:** before bundling, tsc of TypeScript 7 (`TS_VERSION` in `runtimes/versions.env`, a static
  binary checked by its SHA-256) checks the script in the same sandbox, with the settings of
  `deno bundle --check`: strict, every file a module, imports as the bundle resolves them. The globals are
  those the runtime really has: `runtimes/types/gen.py` takes TypeScript's web worker declarations and drops
  every global missing from `runtimes/types/<runtime>-globals.txt` (`TestRuntimeGlobals` compares that list
  with the runtime). So `Deno.*`, `fetch` without an SDK, `indexedDB` or `Worker` are type errors. A script's own
  `tsconfig.json` is not read; `// @ts-nocheck` works as usual. The dev driver checks when its
  `TSBOX_RUNTIME_SPEC` names `typescript` and `types`; boxes of the runtime `deno` keep `deno bundle --check`.
  Not caught: `Intl` and `Temporal` in `quickjs` (they are part of the ES declarations); the runtime gives a
  hint when they are missing.

## Images and building the runtimes

`make runtimes` (`runtimes/build.sh`) builds both runtimes from pinned sources (`runtimes/versions.env`:
tags with commits, downloads with SHA-256, `Cargo.lock`): V8 from source with the V8 sandbox and `--jitless`
compiled in (the first build takes 1-2 hours and about 40 GB), QuickJS-ng for `wasm32-wasip1`, precompiled
with Cranelift on the build machine (the box only gets wasmtime's runtime, no compiler). The result lands in
`out/runtimes` with a `SHA256SUMS` file, together with the type checker (`out/runtimes/typescript`: tsc, its
lib files and `v8.d.ts`/`quickjs.d.ts`); `scripts/build-rootfs.sh` (`make rootfs`, `tsbox setup --runtimes`)
checks it and installs the runtimes to `/opt/tsbox/rt` and the checker to `/opt/tsbox/typescript` in the image.

The v8 build is reproducible for the same build paths (the checkout and `WORK`): the startup snapshot is made
with fixed seeds and the build directories are remapped out of the binary, so two builds from scratch give the
same `tsbox-js`. Built in other directories it differs: Cargo puts the path of path dependencies (the V8
checkout, `runtimes/v8`) into the symbol hashes, which changes the link order. At run time `--rehash-snapshot` gives every isolate its own
string hash seed: without it, every box would share the seed of V8's built-in snapshot, which is the same in
every build of this V8 and so known to anyone (hash flooding with crafted keys).

CI and releases do not build V8: `.github/workflows/runtimes.yml` builds the runtimes once per change of
`runtimes/` and publishes them as release `runtimes-<n>`; `scripts/fetch-runtimes.sh` downloads the archive
pinned in `runtimes/prebuilt.env` (release number and SHA-256) and refuses it unless it was built from the
`runtimes/` of the checkout (`scripts/runtimes-inputs.sh`). After a change of `runtimes/`: raise
`RUNTIMES_RELEASE`, run the workflow with "publish" and put the reported SHA-256 into `runtimes/prebuilt.env`.

The image lists its runtimes in `/etc/tsbox/runtime.json`:

```json
{"default": "v8", "runtimes": [
  {"name": "v8", "argv": ["/opt/tsbox/rt/v8/tsbox-js", "--heap-mib", "{heapMiB}", "{artifact}", "{sid}", "{params}"]},
  {"name": "quickjs", "argv": ["/opt/tsbox/rt/quickjs/tsbox-js", "..."], "missing": ["Intl", "Temporal"]},
  {"name": "deno", "builtin": "deno"}]}
```

Placeholders in `argv`: `{artifact}`, `{sid}`, `{params}` (dropped without parameters), `{heapMiB}`.
tsboxd passes the box's runtime to tsbox-init (`__init --runtime <name>`; under Firecracker in the VM header);
init reports it in its hello and tsboxd refuses a box whose init runs another runtime. The dev driver reads
the list from `TSBOX_RUNTIME_SPEC` (a runtime.json with host paths); without it, it runs scripts with the
host's Deno.

## What quickjs cannot do

| Feature | quickjs | v8 |
|---|---|---|
| `Intl` (NumberFormat, DateTimeFormat, Collator, ...) | missing | yes |
| `Temporal` | missing | yes |
| `CompressionStream` / `DecompressionStream` | missing | yes |
| `Atomics` (incl. `Atomics.waitAsync`) | missing | yes (`waitAsync` only with a shared buffer) |
| `SharedArrayBuffer`, `WebAssembly`, dynamic import at run time | missing | missing (both runtimes) |
| Speed of pure computation | interpreter in WebAssembly, clearly slower | faster (V8 without JIT) |

The globals stay undefined, so feature detection (`typeof Intl === "undefined"`) works. An uncaught error
caused by one of them gets a hint in the log, e.g.

```
Uncaught ReferenceError: Intl is not defined
tsbox: Intl is not available in the JavaScript runtime of this box (quickjs-ng 0.18.0). Start the box with a
runtime that has it (e.g. tsbox run --runtime v8; tsbox doctor lists the runtimes).
```

## Moving from Deno

- An existing installation keeps working: an image without `/etc/tsbox/runtime.json` runs every box with
  Deno, as before. Rebuild the image (`make runtimes rootfs`, or `tsbox setup --force --runtimes <dir>`) to get
  `v8` and `quickjs`; add `DENO=…` / `--deno` to keep `deno` available.
- Scripts that only use `@tsbox/core`, SDKs and web APIs run unchanged on `v8`. Scripts that use `Deno.*`,
  npm/jsr imports or remote imports need `--runtime deno` (and `--allow-runtime …,deno` on the daemon).
- `v8`/`quickjs` boxes are type-checked against their runtime's globals: `Deno.*` is a type error there.
- Artifacts differ (esbuild instead of deno bundle), so the build cache is rebuilt once.

## Security

The platform is only as strong as the weakest runtime the operator allows: a script chooses its runtime, so
an attacker picks the one with the weakest isolation. Allowing a runtime (`--allow-runtime`, per tenant
`--tenant-runtime`) is the lever. `v8` and `quickjs` expose only what tsbox needs (no file system, network,
processes, environment, FFI, WebAssembly or SharedArrayBuffer; the artifact is read before any script code
runs); `deno` relies on Deno's permission flags. In all three cases the driver (gVisor, Firecracker) remains
the isolation boundary.
