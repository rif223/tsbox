# Environment variables

## CLI and daemon

| Variable | Default | Meaning |
|---|---|---|
| `TSBOX_STATE` | see [State](/operations/state) | state directory (boxes, artifacts, logs, kv, SDKs) |
| `TSBOX_HOST` | | address of tsboxd for the CLI (socket path or pipe) |
| `TSBOX_NO_AUTOSTART` | | `1`: the CLI never starts tsboxd on demand |
| `TSBOX_IDLE` | `5m` | idle time after which an autostarted daemon exits |
| `TSBOX_DENO` | `deno` in `PATH` | Deno binary |
| `TSBOX_REQUIRE_ISOLATION` | on for the system daemon | `1`: refuse the dev driver |

## Daemon features

| Variable | Flag | Meaning |
|---|---|---|
| `TSBOX_GATEWAY` | `--gateway` | address of the HTTP gateway, e.g. `127.0.0.1:8080` (off without it) |
| `TSBOX_METRICS_ADDR` | `--metrics-addr` | TCP address for `GET /metrics` |
| `TSBOX_TENANT_LABEL` | `--tenant-label` | label that groups boxes into tenants |
| `TSBOX_TENANT_QUOTA` | `--tenant-quota` | quota per tenant, e.g. `boxes=10,memory=2Gi,cpu=4,pids=1024` |

## gVisor

| Variable | Default | Meaning |
|---|---|---|
| `TSBOX_ROOTFS` | `/var/lib/tsbox/rootfs` | rootfs of profile `default` |
| `TSBOX_PROFILES` | `/var/lib/tsbox/profiles` | directory of named profiles |
| `TSBOX_PLATFORM` | systrap (kvm as fallback) | gVisor platform: `systrap` \| `kvm` |
| `TSBOX_GVISOR_PROBE` | | `0`: skip the test sandbox before gVisor counts as usable |
| `TSBOX_RUNSC_DEBUG` | | directory for runsc's debug logs |

## Firecracker

| Variable | Default | Meaning |
|---|---|---|
| `TSBOX_FIRECRACKER` | `firecracker` in `PATH` | Firecracker binary |
| `TSBOX_FC_KERNEL` | `/var/lib/tsbox/firecracker/vmlinux` | guest kernel |
| `TSBOX_FC_VERSION` | the version pinned in tsbox | `tsbox setup --firecracker`: `latest` or a tag such as `v1.19.0` instead of the pinned release; such downloads are only checked against the release's own hash file |
| `TSBOX_FC_JAILER` | `jailer` from `PATH` if present | `1` (jailer from `PATH`) or a path: run every VMM under the jailer; `0`: without jailer |

## Development and tests

| Variable | Meaning |
|---|---|
| `TSBOX_TEST_DRIVER` | driver of the E2E tests and benchmarks (`dev`, `gvisor`, `firecracker`) |
| `TSBOX_DRIVERS` | drivers for `scripts/wsl-test.sh` |
| `TSBOX_LOAD_BOXES` | number of boxes in the load test |

::: tip Ignored
`TSBOX_DRIVER` is **ignored** (with a warning in the daemon log): there is no default driver – every box names its
own.
:::

## Build of the rootfs

`scripts/build-rootfs.sh` (also used by `tsbox setup`) reads `PROFILE=<name>` to build a named profile into
`TSBOX_PROFILES/<name>`.
