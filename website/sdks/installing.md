# Installing and sharing SDKs

## Three ways to use an SDK

| | How | When |
|---|---|---|
| Bundled | `--sdk kv` | `log`, `kv`, `http`, `inbox`, `cron`, `serve`, `echo` – embedded in the tsbox binary |
| Local path | `--sdk ./sdks/weather`, `"path"` in `tsbox.json` | during development, SDKs that live in your project |
| Installed | `tsbox sdk add …`, then `--sdk weather` | SDKs shared across projects |

## Install

```bash
tsbox sdk add ./sdks/weather                                    # from a directory
tsbox sdk add git+https://github.com/me/tsbox-weather#v1.0.0    # from git, at a ref
tsbox sdk ls
tsbox sdk info weather
tsbox sdk rm weather
```

- Installed SDKs live in the **daemon's state**, pinned in a `lock.json` with their hash.
- Installing and removing are atomic (copy next to the target, rename; `lock.json` changes last).
- `add` / `rm` first ask every reachable tsboxd to end the SDK's provider processes, and refuse while a running
  box uses the SDK.

::: tip System daemon
SDKs you install as a user do not affect the system daemon – for it, `sdk add` has to run as root (with the same
state, `/var/lib/tsbox`).
:::

## Publishing

An SDK is just a directory – publish it as a git repository:

```
tsbox-weather/
  tsbox-sdk.json
  mod.ts
  example.ts
  README.md
  provider/…
```

- Tag releases (`v1.0.0`) so users can pin them: `git+https://…#v1.0.0`.
- Choose an import name in your own scope (`"import": "@acme/weather"`); `@tsbox/` is reserved.
- Ship `example.ts` so `tsbox sdk test` can verify the SDK end to end.
- Document every grant and setting in the manifest's `description` fields – `tsbox sdk info` shows them.

::: warning Review before installing
An SDK with an external provider runs code on your host with the daemon's rights. Read it before you install it.
:::

An SDK index (finding and installing SDKs by name) is planned.
