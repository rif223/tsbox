# Using SDKs and grants

A script reaches the outside of its box only through **SDKs**. Each SDK has to be **activated** for the box, and
most need **grants** – rights the operator gives when starting the box, never the script itself.

## Activate an SDK

::: code-group

```bash [CLI]
tsbox run bot.ts --driver gvisor --sdk kv --sdk http --grant http:host=api.github.com
```

```jsonc [tsbox.json]
"sdks": {
  "kv": {},
  "http": { "grants": { "host": ["api.github.com"] } }
}
```

```go [Go]
SDKs: []tsbox.SDKUse{
  {Name: "kv"},
  {Name: "http", Grants: map[string][]string{"host": {"api.github.com"}}},
},
```

:::

`--sdk` takes the **name** of a bundled or installed SDK, or a **path** to an SDK directory (`--sdk ./sdks/own`).
Importing an SDK that is not activated fails at build time – a script cannot even compile against capabilities it
does not have.

## Grants

```
--grant <sdk>:<right>=<value>        (repeatable)
```

| Example | Meaning |
|---|---|
| `--grant http:host=api.github.com` | may fetch `https://api.github.com/…` |
| `--grant 'http:host=*.example.org'` | any subdomain of `example.org` |
| `--grant 'cron:schedule=nightly=0 3 * * *'` | a schedule named `nightly` |
| `--grant 'cron:schedule=@every 5m'` | a schedule named after its expression |
| `--grant echo:ticks=3` | at most 3 events per `tick` call |

Rights are declared in the SDK's [manifest](/sdks/manifest#permissions) with a type (`string`, `host-pattern`,
`int`, `bytes`, `enum`), whether they are `required` and whether several values are allowed (`multiple`). Grants
of the wrong type or for unknown rights are refused when the box is created. Some providers validate grants
further at that point – `cron` refuses an invalid schedule immediately, not at the first tick.

**Default deny:** a method that names a permission in the manifest can only be called if that right was granted.

## SDK configuration

Operators tune SDKs with settings – limits, time zones, tokens:

```
--sdk-config <sdk>:<name>=<value>    (repeatable)
```

```bash
tsbox run bot.ts --driver gvisor \
  --sdk http --grant http:host=api.github.com \
  --sdk-config http:timeout=5s \
  --sdk kv --sdk-config kv:quota=4Mi \
  --sdk cron --grant 'cron:schedule=@daily' --sdk-config cron:timezone=Europe/Berlin
```

Settings have types too (`string`, `int`, `bool`, `bytes`, `duration`, `secret`). A `secret` must be a reference
– `env:NAME` or `file:path` – and never reaches the box. See [Parameters and secrets](./params-and-secrets).

## What the core checks on every call

Before a call reaches the provider, the host checks, in this order:

1. the SDK is active and the method is in its manifest – otherwise `not_found` (the same answer for both, so a
   script cannot probe which SDKs exist)
2. the right is granted – `permission_denied`
3. the parameters are not too large – `too_large`
4. the rate per script and method – `rate_limited`
5. the concurrency per method, and at most 16 concurrent calls per script
6. the time limit of the method – `timeout`
7. the size of the result – `too_large`

The provider then checks the content (e.g. the URL against the host allowlist). Errors of a provider that are not
SDK errors reach the script only as a neutral `internal`; details stay in the host log.

## Bundled SDKs

| SDK | Import | Needs grants | What for |
|---|---|---|---|
| [`log`](/sdks/log) | `@tsbox/log` | – | structured logs with levels and fields |
| [`kv`](/sdks/kv) | `@tsbox/kv` | – | persistent key-value store per script |
| [`http`](/sdks/http) | `@tsbox/http` | `host` (required) | outgoing HTTPS to granted hosts |
| [`inbox`](/sdks/inbox) | `@tsbox/inbox` | – | messages between host and script |
| [`cron`](/sdks/cron) | `@tsbox/cron` | `schedule` (required) | run code on schedules |
| [`serve`](/sdks/serve) | `@tsbox/serve` | – (activated by `--expose`) | incoming HTTP through the gateway |
| [`echo`](/sdks/echo) | `@tsbox/echo` | `ticks` | template for external providers |

## Inspecting SDKs

```bash
tsbox sdk ls             # bundled and installed SDKs
tsbox sdk info http      # methods, limits, rights, settings
```

To build your own, see [Writing your own SDK](/sdks/writing-an-sdk).
