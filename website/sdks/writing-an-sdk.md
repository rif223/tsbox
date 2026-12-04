# Writing your own SDK

An SDK is how you give scripts a new capability – a database, an internal API, a message queue – without giving
them network access or credentials. This walkthrough builds a working SDK in a few minutes.

## Anatomy

```
greet/
  tsbox-sdk.json    manifest: methods with limits, rights, settings, events
  mod.ts            what the script imports – types + a thin wrapper over @tsbox/core
  example.ts        optional; "tsbox sdk test" runs it in a box
  provider/         host side: an external process (any language)
```

The **script side** (`mod.ts`) only calls `call()` and `on()` from `@tsbox/core`. The **host side** (the
provider) does the actual work and holds any secrets. Between them, tsbox enforces the manifest.

## 1. Scaffold

```bash
tsbox sdk init greet                    # provider in Deno (default)
tsbox sdk init greet --provider go      # … or in Go
```

```
SDK "greet" created in greet (import @sdk/greet).

  tsbox sdk test ./greet --grant greet:greeting=Hello
  tsbox run ./greet/example.ts --sdk ./greet
```

For a Go provider, build it first: `go build -C ./greet/provider -o provider .` (`provider.exe` on Windows).

## 2. The manifest

```json
{
  "name": "greet",
  "version": "0.1.0",
  "tsbox": "^0.1",
  "description": "Description of greet",
  "import": "@sdk/greet",
  "provider": { "exec": ["deno", "run", "--no-prompt", "--no-config", "provider/provider.ts"] },
  "config": {
    "suffix": { "type": "string", "default": "!", "description": "example of an operator setting" }
  },
  "permissions": {
    "greeting": { "type": "string", "description": "greeting the script may use (default: Hello)" }
  },
  "methods": {
    "hello": { "rate": "10/s", "burst": 20, "concurrency": 4, "maxParams": "1Ki", "maxResult": "1Ki", "timeout": "5s" }
  }
}
```

- **config** – settings the *operator* passes with `--sdk-config greet:suffix=?`. Never visible to the script.
- **permissions** – rights the operator grants with `--grant greet:greeting=Hi`. A method can require one with
  `"permission": "greeting"`.
- **methods** – everything the script may call, each with its own rate, concurrency, size and time limits.

See the [manifest reference](./manifest).

## 3. The module

```ts
// mod.ts
import { call } from "@tsbox/core";

/** Greets name with the granted greeting (--grant greet:greeting=…). */
export async function hello(name: string): Promise<string> {
  return (await call<{ text: string }>("greet", "hello", { name })).text;
}
```

Keep it thin: types, argument shaping, nice errors. All checks that matter happen on the host.

## 4. The provider

The provider speaks a small framed protocol over stdin/stdout. The generated Deno provider, shortened:

```ts
function handle(f: Frame): void {
  switch (f.t) {
    case "init":   // once per process: the operator's settings
      suffix = f.p.config.suffix ?? suffix;
      return send({ t: "init_ok" });
    case "open": { // once per script: its grants
      greetings.set(f.sid!, f.p.grants?.greeting?.[0] ?? "Hello");
      return send({ t: "opened", sid: f.sid });
    }
    case "close":
      greetings.delete(f.sid!);
      return;
    case "ping":
      return send({ t: "pong", id: f.id });
    case "call":
      if (f.m === "hello") {
        const text = `${greetings.get(f.sid!)}, ${f.p.name}${suffix}`;
        return send({ t: "ret", sid: f.sid, id: f.id, p: { text } });
      }
      return send({ t: "ret", sid: f.sid, id: f.id, err: { code: "not_found", msg: "unknown method" } });
  }
}
```

See [External providers](./external-providers) for the full protocol. Applications that embed tsbox can also
register a provider written in Go directly – see [Built-in providers](./go-providers).

## 5. Test it

```bash
tsbox sdk test ./greet --grant greet:greeting=Hello
```

```
ok      manifest
ok      Deno
ok      types (mod.ts)
ok      provider conformance
ok      grants
        | Hello, World!
ok      example.ts in a box
```

`sdk test` validates the manifest, type-checks `mod.ts`, checks that the provider handles the handshake, `open`,
unknown methods (`not_found`) and `close`, and finally runs `example.ts` in a dev box – it must exit with `0`.

## 6. Use it

```bash
tsbox run bot.ts --driver gvisor --sdk ./greet --grant greet:greeting=Hi
tsbox types --sdk ./greet          # editor types for @sdk/greet
```

…or install it so it can be used by name:

```bash
tsbox sdk add ./greet
tsbox run bot.ts --driver gvisor --sdk greet --grant greet:greeting=Hi
```

## Design guidelines

- **Least privilege.** Make each method do one narrow thing. Prefer `getWeather(city)` over `request(url)`.
- **Grants describe scope**, settings describe the environment. "Which tables may this script read" is a grant;
  "the database URL" is a setting; "the password" is a `secret` setting.
- **Validate everything in the provider.** The core checks sizes and rates; the content is your job.
- **Set tight limits** in the manifest – they are the script's budget.
- **Return SDK error codes** (`invalid_argument`, `permission_denied`, `not_found`, …). Other errors reach the
  script only as `internal`.
- **Never trust the script.** Everything in `call` parameters is attacker-controlled.
- **Providers are host code.** An external provider runs on the host with the daemon's rights – review it like
  you would a Docker plugin.
