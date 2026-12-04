# Parameters and secrets

tsbox separates two kinds of input strictly:

| | Parameters | Secrets |
|---|---|---|
| Who sees them | the script | only the SDK provider on the host |
| How they are passed | `--params`, `--params-file`, `"params"` | `--sdk-config <sdk>:<name>=env:NAME` or `file:path` |
| Stored by tsboxd | yes, in the box specification | only the **reference** (`env:NAME`, `file:path`) |
| Visible in `tsbox inspect` | yes | no – only the reference |

## Parameters

Parameters are JSON for the script – configuration that is **not secret**:

::: code-group

```bash [CLI]
tsbox run bot.ts --driver gvisor --params '{"channel":"general","interval":60}'
tsbox run bot.ts --driver gvisor --params-file params.json
```

```jsonc [tsbox.json]
"scripts": {
  "main": { "entry": "bot.ts", "params": { "channel": "general", "interval": 60 } }
}
```

:::

```ts
import { script } from "@tsbox/core";

const { channel, interval } = script.params as { channel: string; interval: number };
```

Files for `--params-file` and `tsbox.json` may be UTF-8 with or without BOM, or UTF-16 (what PowerShell's
`Out-File` writes).

::: tip Quoting on Windows
PowerShell 5.1 strips inner quotes of arguments. Write `--params '{\"n\":1}'` in PowerShell,
`"{\"n\":1}"` in cmd – or simply use `--params-file`.
:::

## Secrets

A script never sees a secret. Instead, the SDK that needs it – e.g. `serve` for a bearer token, or your own
SDK for an API key – is configured with a **reference**:

```bash
export BOT_TOKEN=s3cr3t
tsbox run --expose bot.ts --driver gvisor --sdk serve --sdk-config serve:token=env:BOT_TOKEN

# your own SDK whose provider calls an API with a key
tsbox run bot.ts --driver gvisor --sdk ./sdks/weather --sdk-config weather:apiKey=file:/etc/tsbox/weather.key
```

This is the core idea of tsbox's SDK model: the *provider* on the host holds the credential and performs the
privileged action; the script only asks for it through a narrow, rate-limited method.

| Reference | Resolved |
|---|---|
| `env:NAME` | from the environment of the **CLI** that starts the box |
| `file:path` | read on the host from the file (by tsboxd, with its rights) |

How it is protected:

- The CLI sends `env:` values along with the request; **tsboxd keeps them in memory only** and never falls back to
  its own environment.
- The state on disk, `tsbox inspect`, logs and events contain only the reference – verified by a test with a
  canary value.
- The `start` frame sent into the box contains no configuration, and the box's environment is empty. A test
  searches the memory of every box process (including gVisor's sentry) for the canary.

::: warning After a daemon restart
Because `env:` values are only in memory, a box that uses them cannot start by itself after tsboxd restarts. Start
it again with `tsbox start <box>` from a shell that has the variable – the CLI passes the value again. `file:`
references do not have this limitation.
:::

## Which SDK settings are secrets?

Settings of type `secret` in the [manifest](/sdks/manifest#config) accept only `env:` or `file:` references. In the
bundled SDKs:

| SDK | Setting | Purpose |
|---|---|---|
| `serve` | `token` | only requests with `Authorization: Bearer <token>` get through the gateway |

Your own SDKs can declare as many `secret` settings as they need; the provider reads them on the host via
`Session.Config()`.
