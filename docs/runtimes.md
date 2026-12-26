# JavaScript runtimes per box (rtbench prototype)

A box names its JavaScript runtime like its driver. The operator decides which runtimes boxes may use.

```sh
tsbox daemon --allow-runtime quickjs,v8 --default-runtime v8   # operator
tsbox run --driver gvisor --runtime quickjs app.ts              # box with quickjs
tsbox run --driver gvisor app.ts                                # box with the default (v8)
tsbox up --runtime quickjs                                      # boxes of tsbox.json without "runtime"
```

`tsbox.json`: `"boxes": {"api": {"driver": "gvisor", "runtime": "quickjs", ...}}`.

- Without `--allow-runtime` boxes cannot choose: every box gets the image's default runtime and `--runtime`
  is refused ("this daemon offers no runtime choice").
- A runtime the daemon does not allow is refused before the build:
  `runtime "x" is not allowed for this daemon (allowed: quickjs, v8; tsbox daemon --allow-runtime)`.
- A runtime the image does not contain is refused too (`not installed in this image (installed: ...)`).
- Per tenant (label of `--tenant-label`): `--tenant-runtime a=quickjs --tenant-runtime '*=quickjs+v8'`
  (`*` = tenants without an own rule and boxes without the label). A tenant's default is the daemon's default
  if the tenant may use it, else the first runtime of its rule.
- `tsbox doctor` lists the runtimes (allowed, default, missing features); `tsbox ps` has a RUNTIME column,
  `tsbox inspect` shows `"runtime"`.
- `--heap` applies to every runtime (`{heapMiB}` in the runtime's argv).

The image lists its runtimes in `/etc/tsbox/runtime.json`:

```json
{"default": "v8", "runtimes": [
  {"name": "v8", "argv": ["/opt/rt/v8/bin/tsbox-js", "--heap-mib", "{heapMiB}", "{artifact}", "{sid}", "{params}"]},
  {"name": "quickjs", "argv": ["/opt/rt/quickjs/bin/tsbox-js", "..."], "missing": ["Intl", "Temporal"]}]}
```

tsboxd passes the box's runtime to tsbox-init (`__init --runtime <name>`; under Firecracker in the VM
header); init reports it in its hello and tsboxd refuses a box whose init runs another runtime.

## What quickjs cannot do

| Feature | quickjs | v8 |
|---|---|---|
| `Intl` (NumberFormat, DateTimeFormat, Collator, ...) | missing | yes |
| `Temporal` | missing | yes |
| `CompressionStream` / `DecompressionStream` | missing | yes |
| `Atomics` (incl. `Atomics.waitAsync`) | missing | yes (`waitAsync` only with a shared buffer) |
| `SharedArrayBuffer` | missing | missing (both runtimes) |
| Speed of pure computation | interpreter in WebAssembly, clearly slower | faster (V8 without JIT) |

The globals stay undefined, so feature detection (`typeof Intl === "undefined"`) works. An uncaught error
caused by one of them gets a hint in the log, e.g.

```
Uncaught ReferenceError: Intl is not defined
tsbox: Intl is not available in the JavaScript runtime of this box (quickjs-ng 0.18.0). Start the box with a
runtime that has it (e.g. tsbox run --runtime v8; tsbox doctor lists the runtimes).
```

## Security

The platform is only as strong as the weakest runtime the operator allows: a script chooses its runtime, so
an attacker picks the one with the weakest isolation. Allowing a runtime (`--allow-runtime`, per tenant
`--tenant-runtime`) is the lever.
