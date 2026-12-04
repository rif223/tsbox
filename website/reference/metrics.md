# Metrics

tsboxd exposes Prometheus metrics:

- `GET /v1/metrics` on the API socket, always;
- `GET /metrics` on a TCP address that serves nothing else, with `tsbox daemon --metrics-addr 127.0.0.1:9464`
  (`TSBOX_METRICS_ADDR`).

Metrics contain box and script names, states, limits, measurements, restarts, SDK calls and tenant sums – never
specifications or secrets. **Bind the address to loopback or a monitoring network:** box names may be sensitive.

```yaml
# prometheus.yml
scrape_configs:
  - job_name: tsbox
    static_configs:
      - targets: ["127.0.0.1:9464"]
```

## Daemon

| Metric | Type | Meaning |
|---|---|---|
| `tsbox_info` | gauge | version of tsboxd |
| `tsbox_boxes` | gauge | boxes known to tsboxd by state |
| `tsbox_dropped_total` | counter | engine events and log lines dropped because of a full queue |

## Boxes

| Metric | Type | Meaning |
|---|---|---|
| `tsbox_box_up` | gauge | 1 if the box is starting, running or stopping |
| `tsbox_box_memory_bytes` | gauge | memory used by the box |
| `tsbox_box_memory_peak_bytes` | gauge | peak memory of the box |
| `tsbox_box_memory_limit_bytes` | gauge | memory limit |
| `tsbox_box_cpu_cores` | gauge | CPU used (cores) |
| `tsbox_box_cpu_limit_cores` | gauge | CPU limit |
| `tsbox_box_pids` | gauge | processes and threads |
| `tsbox_box_pids_limit` | gauge | PID limit |
| `tsbox_box_oom_kills_total` | counter | kernel OOM kills in the box |
| `tsbox_box_dropped_events_total` | counter | SDK events dropped for the box (full queue) |

## Scripts

| Metric | Type | Meaning |
|---|---|---|
| `tsbox_script_up` | gauge | 1 if the script is starting, running or ready |
| `tsbox_script_rss_bytes` | gauge | private memory |
| `tsbox_script_heap_used_bytes` | gauge | V8 heap used |
| `tsbox_script_cpu_cores` | gauge | CPU used (cores) |
| `tsbox_script_threads` | gauge | threads |
| `tsbox_script_restarts_total` | counter | restarts since the box started |
| `tsbox_script_healthy` | gauge | 1 if the last health check passed (label `state`) |
| `tsbox_script_health_failing_streak` | gauge | failed health checks in a row |
| `tsbox_script_log_lines_dropped_total` | counter | log lines over the rate limit (20/s, burst 100) |

## SDKs and gateway

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `tsbox_sdk_calls_total` | counter | `box, sdk, method, code` | finished SDK calls by result (`ok` or the error code; unknown SDKs as `_unknown`, unknown codes as `other`) |
| `tsbox_gateway_requests_total` | counter | `box, code` | requests of the gateway by box and status code |

## Tenants

| Metric | Type | Meaning |
|---|---|---|
| `tsbox_tenant_boxes` | gauge | boxes of the tenant |
| `tsbox_tenant_running` | gauge | running boxes of the tenant |
| `tsbox_tenant_memory_limit_bytes` | gauge | sum of the memory limits of running boxes |
| `tsbox_tenant_cpu_limit_cores` | gauge | sum of the CPU limits of running boxes |
| `tsbox_tenant_quota_memory_bytes` | gauge | memory quota |
| `tsbox_tenant_quota_cpu_cores` | gauge | CPU quota |

## Useful alerts

```yaml
groups:
  - name: tsbox
    rules:
      - alert: TsboxScriptUnhealthy
        expr: tsbox_script_health_failing_streak >= 3
        for: 5m
      - alert: TsboxScriptRestarting
        expr: increase(tsbox_script_restarts_total[15m]) > 3
      - alert: TsboxBoxNearMemoryLimit
        expr: tsbox_box_memory_bytes / tsbox_box_memory_limit_bytes > 0.9
        for: 10m
      - alert: TsboxSdkErrors
        expr: sum by (box, sdk) (rate(tsbox_sdk_calls_total{code!="ok"}[5m])) > 1
```
