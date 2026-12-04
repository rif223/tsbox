# Units and formats

The same syntax applies on the CLI, in `tsbox.json` and in SDK manifests.

## Sizes

| Written | Bytes |
|---|---|
| `512` | 512 |
| `512B` | 512 |
| `64Ki` | 65,536 |
| `128Mi` | 134,217,728 |
| `1.5Gi` | 1,610,612,736 |
| `10M` / `10MB` | 10,000,000 |

Binary suffixes `Ki`, `Mi`, `Gi`; decimal `K`, `M`, `G` (on the CLI and in `tsbox.json` also `KB`, `MB`, `GB`). In `tsbox.json` a size may also be a plain number of bytes. `Inf`, `NaN` and
values from 2⁶³ are rejected.

## Durations

Go syntax: `500ms`, `30s`, `5m`, `1h30m`, and `0`. `tsbox stop -t` also accepts a bare number of seconds
(`-t 10`).

## Rates (manifests)

`10/s`, `600/m`, `5/h` or a bare number (per second).

## Points in time

`--since` takes RFC 3339 (`2026-12-04T08:00:00Z`) or a duration back from now (`10m`, `1h`).

## Restart policies

`no`, `on-failure`, `on-failure:<max failures>`, `always`.

## Quotas

`boxes=10,memory=2Gi,cpu=4,pids=1024` – any subset.

## Grants and settings

```
--grant <sdk>:<right>=<value>
--sdk-config <sdk>:<name>=<value>
```

Everything after the first `=` is the value, so values may contain `=` and spaces
(`'cron:schedule=nightly=0 3 * * *'`).

## Names

| Name | Pattern |
|---|---|
| box | `[a-z0-9-]{1,48}` |
| storage area | `[a-z0-9-]{1,48}` |
| script | `[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}` |
| SDK | `[a-z][a-z0-9-]{0,31}` |
| right, setting | `[a-zA-Z][a-zA-Z0-9_]{0,31}` |
| serve endpoint | `a-z`, `0-9`, `_`, `-` |
| label key | anything but the prefix `tsbox.` |
