# @tsbox/echo (template)

A template SDK with an **external provider** written in Deno. It shows methods, a grant, a setting and events –
copy it as a starting point, or use [`tsbox sdk init`](./writing-an-sdk).

```bash
tsbox run examples/echo.ts --driver dev --sdk echo --grant echo:ticks=3
```

```ts
import { echo, onTick, tick } from "@tsbox/echo";

console.log(await echo("hello"));            // "echo: hello"
const stop = onTick((n) => console.log("tick", n));
console.log("sent:", await tick(5));         // at most the granted 3
stop();
```

## API

```ts
function echo(text: string): Promise<string>;           // text back with a prefix
function tick(n: number): Promise<number>;              // n "tick" events (n ≤ grant echo:ticks, default 3)
function onTick(fn: (n: number) => void): () => void;   // subscribe to them
```

## Manifest

```json
{
  "name": "echo",
  "version": "0.1.0",
  "tsbox": "^0.1",
  "provider": { "exec": ["deno", "run", "--no-prompt", "--no-config", "provider/provider.ts"] },
  "config": { "prefix": { "type": "string", "default": "echo: " } },
  "permissions": { "ticks": { "type": "int" } },
  "methods": {
    "echo": { "rate": "20/s", "burst": 40, "maxParams": "4Ki", "maxResult": "8Ki", "timeout": "5s" },
    "tick": { "rate": "2/s", "burst": 4, "maxParams": "256", "maxResult": "256", "timeout": "10s" }
  },
  "events": { "tick": {} }
}
```

`"deno"` in `exec` stands for the host's Deno. The provider source is in
[`sdks/echo/provider/provider.ts`](https://github.com/rif223/tsbox/blob/main/sdks/echo/provider/provider.ts); the
protocol is described in [External providers](./external-providers).
