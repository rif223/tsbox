# Quick start

This page takes you from zero to a sandboxed, long-running script in a few minutes. It assumes tsbox and Deno
are [installed](./installation).

## 1. Pick a driver

Every box names its driver – there is no default, so a box never silently runs without isolation.

```bash
tsbox doctor     # lists the usable drivers
```

| You are on | Use |
|---|---|
| Linux with gVisor (`sudo tsbox setup`) | `--driver gvisor` |
| Linux with KVM and `sudo tsbox setup --firecracker` | `--driver firecracker` |
| Windows, macOS, Linux without gVisor | `--driver dev` – **not isolated**, trusted code only |

The examples below use `--driver dev` so they work everywhere. Replace it with `gvisor` on Linux.

## 2. Hello, box

```ts
// hello.ts
import { script } from "@tsbox/core";

console.log(`Hello from the box! Script: ${script.name}, Deno ${Deno.version.deno}`);
```

```bash
tsbox run hello.ts --driver dev
```

tsbox bundles and type-checks the script, starts a box (named `hello-<random>` unless you pass `--name`),
streams its logs, exits with the script's exit code and removes the box again. A second run comes from the build cache and starts almost instantly.

::: tip Examples in the repository
```bash
git clone https://github.com/rif223/tsbox && cd tsbox
tsbox run examples/hello.ts --driver dev
```
:::

## 3. Give the script a capability

A script has no network. To call an API, activate the `http` SDK and grant a host:

```ts
// fetch.ts
import { fetch } from "@tsbox/http";

const r = await fetch("https://api.github.com/repos/denoland/deno");
const repo = r.json<{ full_name: string; stargazers_count: number }>();
console.log(`${repo.full_name}: ${repo.stargazers_count} stars (HTTP ${r.status})`);
```

```bash
tsbox run fetch.ts --driver dev --sdk http --grant http:host=api.github.com
```

Try fetching another host: the call fails with `permission_denied`. Grants are checked on the host for every call.

## 4. Keep state

```ts
// counter.ts
import { kv } from "@tsbox/kv";

const n = await kv.incr("runs");
console.log(`this script ran ${n} times`);
```

```bash
tsbox run counter.ts --driver dev --sdk kv
tsbox run counter.ts --driver dev --sdk kv     # → 2
```

The data lives on the host, in a storage area that `tsbox run` names after the script file (`counter`), so it
survives the box. Use `--storage <name>` to choose another one.

## 5. Run a service in the background

A script ends as soon as its event loop is empty. A service keeps itself alive – by subscribing to events or
with `keepAlive()`:

```ts
// ticker.ts
import { health, keepAlive } from "@tsbox/core";

keepAlive();
let ticks = 0;
setInterval(() => console.log("tick", ++ticks), 5_000);
health(() => ticks > 0 || "no tick yet");
```

```bash
tsbox run -d --name ticker --restart always --driver dev ticker.ts
tsbox ps                    # list boxes
tsbox logs -f ticker        # follow its logs
tsbox stats                 # live RAM / CPU / PIDs / restarts
tsbox health ticker         # run its health check now
tsbox stop ticker && tsbox rm ticker
```

## 6. Several boxes as a project

```jsonc
// tsbox.json
{
  "boxes": {
    "ticker": {
      "driver": "dev",
      "restart": "always",
      "scripts": { "main": { "entry": "ticker.ts" } }
    },
    "counter": {
      "driver": "dev",
      "sdks": { "kv": {} },
      "scripts": { "main": { "entry": "counter.ts" } }
    }
  }
}
```

```bash
tsbox up -d     # create / update all boxes of the project
tsbox down      # remove them (kv data stays)
```

## Where to go next

- [Core concepts](./concepts) – boxes, scripts, SDKs and grants in detail
- [Scripts and @tsbox/core](./scripts) – lifecycle, `ready()`, `keepAlive()`, parameters
- [SDKs](/sdks/) – everything the bundled SDKs can do
- [Incoming HTTP](./http-gateway) – make a box answer HTTP requests
