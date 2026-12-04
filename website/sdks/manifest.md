# Manifest (tsbox-sdk.json)

Every SDK has a manifest in its root directory. It is strict: unknown fields are errors.

```json
{
  "name": "http",
  "version": "0.1.0",
  "tsbox": "^0.1",
  "description": "HTTP fetch with host allowlist, size and time limit",
  "import": "@tsbox/http",
  "module": "mod.ts",
  "requires": [],
  "provider": { "builtin": "http" },
  "config": {
    "maxBody": { "type": "bytes", "default": "1Mi", "description": "largest response body" },
    "token": { "type": "secret" }
  },
  "permissions": {
    "host": { "type": "host-pattern", "multiple": true, "required": true }
  },
  "methods": {
    "fetch": {
      "permission": "host",
      "rate": "10/s", "burst": 20, "concurrency": 4,
      "maxParams": "256Ki", "maxResult": "1020Ki", "timeout": "30s"
    }
  },
  "events": { "tick": { "description": "…" } }
}
```

## Top level

| Field | Required | Meaning |
|---|---|---|
| `name` | ✅ | `[a-z][a-z0-9-]{0,31}` – used in `--sdk`, `--grant <name>:…`, `call(<name>, …)` |
| `version` | ✅ | semver, e.g. `0.1.0` |
| `tsbox` | ✅ | SDK API version: `^0.1` or `0.1` |
| `description` | | shown by `tsbox sdk ls` / `info` |
| `import` | | import name; default `@tsbox/<name>`. Pattern `@scope/name`; `@tsbox/` is reserved for bundled SDKs |
| `module` | | the TS module, default `mod.ts`; must be in the SDK's root directory |
| `requires` | | names of other SDKs that must be activated as well |
| `provider` | ✅ | `{"builtin": "<name>"}` or `{"exec": [...]}` |
| `config` | | operator settings |
| `permissions` | | rights that need a grant |
| `methods` | ✅ | callable methods with limits |
| `events` | | events the provider may emit |

## provider

```json
{ "builtin": "kv" }
```

A provider registered in the engine (`tsbox.WithProvider` – see [Built-in providers](./go-providers)).

```json
{ "exec": ["deno", "run", "--no-prompt", "--no-config", "provider/provider.ts"] }
{ "exec": ["./provider/provider"] }
```

An external process. Paths are relative to the SDK directory; `deno` stands for the host's Deno. See
[External providers](./external-providers).

## config

Operator settings: `--sdk-config <sdk>:<name>=<value>`, `"config"` in `tsbox.json`. Never visible to the script.

```json
"config": {
  "timeout": { "type": "duration", "default": "10s", "description": "time limit per request" },
  "apiKey":  { "type": "secret", "required": true }
}
```

| Field | Meaning |
|---|---|
| `type` | `string`, `int`, `bool`, `bytes`, `duration`, `secret` |
| `default` | default value (as text) |
| `required` | the box is refused without it |
| `description` | shown by `tsbox sdk info` |

A `secret` accepts only `env:NAME` or `file:path` – see [Parameters and secrets](/guide/params-and-secrets).

## permissions

Rights the script gets only with an explicit grant: `--grant <sdk>:<right>=<value>`.

```json
"permissions": {
  "host":  { "type": "host-pattern", "multiple": true, "required": true },
  "table": { "type": "enum", "values": ["users", "orders"], "multiple": true },
  "ticks": { "type": "int" }
}
```

| Field | Meaning |
|---|---|
| `type` | `string`, `host-pattern`, `int`, `bytes`, `enum` |
| `values` | allowed values for `enum` |
| `multiple` | the right can be granted several times |
| `required` | the box is refused without at least one grant |
| `description` | shown in errors and `tsbox sdk info` |

Names: `[a-zA-Z][a-zA-Z0-9_]{0,31}`. A `host-pattern` is a host name (`api.github.com`), optionally with
`*.` (`*.example.org`) and a port – never a URL.

## methods

```json
"methods": {
  "get": { "rate": "200/s", "burst": 400, "concurrency": 16, "maxParams": "1Ki", "maxResult": "80Ki", "timeout": "5s" }
}
```

| Field | Default | Max | Meaning |
|---|---|---|---|
| `permission` | – | | right that must be granted to call this method |
| `rate` | `50/s` | | calls per script: `10/s`, `600/m`, `5/h` |
| `burst` | `100` | | burst of the rate |
| `concurrency` | `8` | 64 | concurrent calls of this method per script |
| `maxParams` | `64Ki` | 1 MiB − 4 KiB | size of the parameters (JSON) |
| `maxResult` | `512Ki` | 1 MiB − 4 KiB | size of the result (JSON) |
| `timeout` | `30s` | `5m` | time limit of a call |
| `description` | | | shown by `tsbox sdk info` |

Independently, every script may have at most 16 concurrent SDK calls in total.

## events

```json
"events": { "tick": { "description": "a schedule is due" } }
```

Events the provider may emit to scripts that subscribed with `on(<sdk>, <event>, …)`. Names:
`[a-zA-Z][a-zA-Z0-9_]{0,31}` or `[A-Z][A-Z0-9_]{0,63}`. Emitting an event that is not in the manifest fails.
