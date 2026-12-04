# Monitoring

## Prometheus

```bash
tsbox daemon --metrics-addr 127.0.0.1:9464     # or TSBOX_METRICS_ADDR
curl http://127.0.0.1:9464/metrics
```

The metrics listener serves only `/metrics` – never the API. `GET /v1/metrics` on the socket works without it.
All metrics: [Metrics reference](/reference/metrics).

```yaml
scrape_configs:
  - job_name: tsbox
    static_configs:
      - targets: ["127.0.0.1:9464"]
```

Metrics contain box and script names. Bind the address to loopback or a monitoring network.

## Events

Events are the best source for "what happened":

```bash
tsbox events --json | your-log-shipper
```

or, from Go, `client.Events(ctx, since, "")`. Watch especially for `circuit_open`, `box_quarantined`,
`integrity_failed`, `oom`, `violation` and `script_unhealthy`.

## Logs

Script logs are JSON lines in `<state>/boxes/<box>/logs/<script>.log` (rotated at 10 MiB, two files). Ship them
with any file-based log collector, or stream them:

```bash
tsbox logs -f -t bot
```

The daemon's own log goes to the journal (`journalctl -u tsboxd`) or, for an autostarted daemon,
`<state>/tsboxd.log`.

## Health

- `tsbox ps` shows unhealthy scripts as `running (unhealthy)`.
- `tsbox health <box>` runs the checks now; exit code `1` if one fails – usable from external monitoring.
- `tsbox_script_healthy`, `tsbox_script_health_failing_streak` for alerting.

## What to alert on

| Signal | Metric / event |
|---|---|
| A script keeps failing | `increase(tsbox_script_restarts_total[15m])`, event `circuit_open` |
| A script is unhealthy | `tsbox_script_health_failing_streak >= retries` |
| A box is close to its memory limit | `tsbox_box_memory_bytes / tsbox_box_memory_limit_bytes` |
| OOM kills | `increase(tsbox_box_oom_kills_total[1h])` |
| SDK calls fail | `rate(tsbox_sdk_calls_total{code!="ok"}[5m])` |
| Rate limits hit | `tsbox_sdk_calls_total{code="rate_limited"}` |
| Log lines dropped | `tsbox_script_log_lines_dropped_total` |
| Gateway errors | `tsbox_gateway_requests_total{code=~"5.."}` |
| Tampering | events `integrity_failed`, `violation` |
